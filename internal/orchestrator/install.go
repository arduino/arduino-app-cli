// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/docker/cli/cli/command"
	yaml "github.com/goccy/go-yaml"

	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

type InstallReleaseResult struct {
	AppID   appid.ID
	Release ReleaseResult
	Name    string
	Path    *paths.Path
}

type ReleaseResult struct {
	Schema       int        `yaml:"schema"`
	Target       string     `yaml:"target"`
	ReleaseLabel string     `yaml:"release_label,omitempty"`
	CreatedAt    *time.Time `yaml:"created_at,omitempty"`
	Notes        string     `yaml:"notes,omitempty"`
	ID           string     `yaml:"-"`
}

// InstallRelease unpacks a release archive into the releases dir as the app it runs
// as: src is the app folder, prebuild the .cache, and prepare downloads what it needs.
//
// TODO: the unpacking needs a rewrite of its own.
func InstallRelease(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	archive *paths.Path,
	idProvider *appid.Provider,
	cfg config.Configuration,
	plat platform.Platform,
	prepare bool,
	cb func(StreamMessage),
) (InstallReleaseResult, error) {
	if cb == nil {
		cb = func(StreamMessage) {}
	}
	if archive == nil || archive.NotExist() {
		return InstallReleaseResult{}, fmt.Errorf("%w: %s not found", ErrBadRequest, archive)
	}

	// The name is read before extracting: the staging dir is named after it.
	releaseName, err := readReleaseName(archive)
	if err != nil {
		return InstallReleaseResult{}, err
	}
	if !app.IsValidFolderName(releaseName) {
		return InstallReleaseResult{}, withKind(ErrArchiveRejected, fmt.Errorf("%w: release name %q is not valid", ErrBadRequest, releaseName))
	}
	releasePath := cfg.ReleasesDir().Join(releaseName)
	if releasePath.Exist() {
		return InstallReleaseResult{}, fmt.Errorf("%w: %s is already installed", ErrAppAlreadyExists, releaseName)
	}

	// Staged beside what it installs, so that installing it is a rename on the same
	// filesystem and nothing half extracted is ever started.
	stagingDir, cleanup, err := app.MkTmpAppDir(cfg.ReleasesDir(), releaseName)
	if err != nil {
		return InstallReleaseResult{}, fmt.Errorf("failed to create the staging dir: %w", err)
	}
	defer cleanup()

	if err := extractRelease(archive, releaseName, stagingDir, appLayout); err != nil {
		return InstallReleaseResult{}, err
	}

	// The manifest the archive ships is kept as it is: it is what marks the app as
	// installed from a release, and it holds more than an install reads.
	manifest, err := readReleaseManifest(stagingDir)
	if err != nil {
		return InstallReleaseResult{}, withKind(ErrAppYamlInvalid, fmt.Errorf("%w: %s: %v", ErrBadRequest, archive.Base(), err))
	}
	// A newer layout may hold the facts elsewhere, so the ones read here are not trusted.
	if manifest.Schema > app.ReleaseManifestSchema {
		return InstallReleaseResult{}, withKind(ErrAppNotCompatible, fmt.Errorf("%w: %s is schema %d and needs a newer cli", ErrBadRequest, archive.Base(), manifest.Schema))
	}
	if manifest.Target != plat.BoardName {
		return InstallReleaseResult{}, withKind(ErrAppNotCompatible, fmt.Errorf("%w: the release is built for %s, this board is a %s", ErrBadRequest, manifest.Target, plat.BoardName))
	}

	if err := stagingDir.Join(app.DataDirName).MkdirAll(); err != nil {
		return InstallReleaseResult{}, fmt.Errorf("failed to create the data dir: %w", err)
	}
	if _, err := app.Load(stagingDir); err != nil {
		return InstallReleaseResult{}, withKind(ErrAppYamlInvalid, fmt.Errorf("%w: the release does not hold a valid app: %v", ErrBadRequest, err))
	}

	// Checked again: another install may have taken the name while this one extracted.
	if releasePath.Exist() {
		return InstallReleaseResult{}, fmt.Errorf("%w: %s is already installed", ErrAppAlreadyExists, releaseName)
	}
	// Before the rename: the models go to the board, so the staged copy of them must not
	// stay in the app folder the release installs as.
	if err := installEIModels(stagingDir.Join(releaseCustomEIDir), cfg.EIModelsDir()); err != nil {
		return InstallReleaseResult{}, err
	}
	info, err := os.Stat(stagingDir.String())
	if err != nil {
		return InstallReleaseResult{}, fmt.Errorf("failed to stat the release dir: %w", err)
	}
	if err := os.Chmod(stagingDir.String(), info.Mode()&^os.ModePerm|0o770); err != nil {
		return InstallReleaseResult{}, fmt.Errorf("failed to set release dir permissions: %w", err)
	}
	fatomic.Sync()
	if err := stagingDir.Rename(releasePath); err != nil {
		return InstallReleaseResult{}, fmt.Errorf("failed to install the release: %w", err)
	}

	appID, err := idProvider.IDFromPath(releasePath)
	if err != nil {
		return InstallReleaseResult{}, err
	}

	// Loaded from where it is installed: the render resolves absolute paths, so the
	// staging dir must not be the one they point at.
	installedApp, err := app.Load(releasePath)
	if err != nil {
		return InstallReleaseResult{}, fmt.Errorf("failed to load the installed release: %w", err)
	}
	prj, err := renderRelease(ctx, docker, provisioner, installedApp, cfg, plat)
	if err != nil {
		return InstallReleaseResult{}, err
	}
	fatomic.Sync()
	if prepare {
		// The release is installed either way: what failed is a download a start does
		// again, so it is worth saying which of the two the caller is looking at.
		if err := PrepareRelease(ctx, docker, installedApp, prj, cfg, plat, cb); err != nil {
			return InstallReleaseResult{}, fmt.Errorf("%s is installed, but %w", releaseName, err)
		}
	}

	return InstallReleaseResult{
		AppID: appID,
		// What GetRelease will read back off the folder the app was just installed in.
		Release: ReleaseResult{
			Schema: manifest.Schema,
			Target: manifest.Target,
			ID:     releaseName,
		},
		Name: manifest.Name,
		Path: releasePath,
	}, nil
}

// appLayout is the app the release is run as: src is the app folder and prebuild is
// the .cache a start would otherwise generate. The rest is the release alone.
func appLayout(entry string) string {
	switch dir, rest, _ := strings.Cut(entry, "/"); dir {
	case releaseSrcDir:
		return rest
	case app.PrebuildDirName:
		return path.Join(".cache", rest)
	case app.DataDirName:
		// Ships beside src, installs as the data folder of the app.
		return path.Join(app.DataDirName, rest)
	case releaseCustomEIDir:
		// Ships beside src, installs where the board keeps its own models.
		return path.Join(releaseCustomEIDir, rest)
	case app.ReleaseManifestFileName:
		return app.ReleaseManifestFileName
	default:
		return ""
	}
}

// installEIModels copies the models a release ships where the board keeps its own, which
// is where the frozen compose binds them from. One already there is kept: an app uses it.
//
// The copy is never a move: the models are under $HOME, another partition on the board.
func installEIModels(shippedDir *paths.Path, eiModelsDir *paths.Path) error {
	if shippedDir.NotExist() {
		return nil
	}

	// One folder per model, named by the id the build staged it under.
	modelDirs, err := shippedDir.ReadDir(paths.FilterDirectories())
	if err != nil {
		return fmt.Errorf("failed to read the models of the release: %w", err)
	}

	for _, modelDir := range modelDirs {
		installPath := eiModelsDir.Join(modelDir.Base())
		if installPath.Exist() {
			slog.Info("the board already holds the model the release ships", slog.String("model", modelDir.Base()))
			continue
		}
		if err := modelDir.CopyDirTo(installPath); err != nil {
			return fmt.Errorf("failed to install the model %q of the release: %w", modelDir.Base(), err)
		}
		// The archive ships every file outside prebuild as not executable.
		if err := changeModelFilePermission(installPath); err != nil {
			return fmt.Errorf("failed to make the model %q of the release executable: %w", modelDir.Base(), err)
		}
	}
	// The app folder is what the staging dir becomes, and the models are not part of it.
	return shippedDir.RemoveAll()
}

func openReleaseArchive(archive *paths.Path) (*tar.Reader, func(), error) {
	file, err := archive.Open()
	if err != nil {
		return nil, nil, fmt.Errorf("cannot open %s: %w", archive, err)
	}
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		file.Close()
		return nil, nil, archiveReadError(archive, err)
	}
	closeArchive := func() {
		gzipReader.Close()
		file.Close()
	}
	return tar.NewReader(gzipReader), closeArchive, nil
}

// archiveReadError is a bad request unless the file itself cannot be read.
func archiveReadError(archive *paths.Path, err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return fmt.Errorf("cannot read %s: %w", archive.Base(), err)
	}
	return withKind(ErrArchiveRejected, fmt.Errorf("%w: %s is not a valid release archive: %v", ErrBadRequest, archive.Base(), err))
}

func releaseEntryRoot(name string) (root string, entry string) {
	root, entry, _ = strings.Cut(path.Clean(filepath.ToSlash(name)), "/")
	return root, entry
}

// readReleaseName returns the folder the archive is rooted at, read off its first
// entry alone. extractRelease checks that every other entry is under it.
func readReleaseName(archive *paths.Path) (string, error) {
	tarReader, closeArchive, err := openReleaseArchive(archive)
	if err != nil {
		return "", err
	}
	defer closeArchive()

	header, err := tarReader.Next()
	if errors.Is(err, io.EOF) {
		return "", withKind(ErrArchiveRejected, fmt.Errorf("%w: %s is empty", ErrBadRequest, archive.Base()))
	}
	if err != nil {
		return "", archiveReadError(archive, err)
	}
	root, _ := releaseEntryRoot(header.Name)
	if root == "" || root == "." || root == ".." {
		return "", withKind(ErrArchiveRejected, fmt.Errorf("%w: %s is not rooted at a single release folder", ErrBadRequest, archive.Base()))
	}
	return root, nil
}

// extractRelease unpacks the archive into destDir, each entry where layout puts it.
// Every entry must be under releaseName, the folder readReleaseName returned.
func extractRelease(archive *paths.Path, releaseName string, destDir *paths.Path, layout func(entry string) string) error {
	tarReader, closeArchive, err := openReleaseArchive(archive)
	if err != nil {
		return err
	}
	defer closeArchive()

	// The files are written through a root, so that neither a name nor a symlink of
	// the archive can write outside of the folder being installed.
	destRoot, err := os.OpenRoot(destDir.String())
	if err != nil {
		return fmt.Errorf("failed to open the staging dir: %w", err)
	}
	defer destRoot.Close()

	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return archiveReadError(archive, err)
		}

		root, entry := releaseEntryRoot(header.Name)
		if root != releaseName {
			return withKind(ErrArchiveRejected, fmt.Errorf("%w: %s is not rooted at a single release folder", ErrBadRequest, archive.Base()))
		}
		if entry == "" {
			continue
		}

		target := layout(entry)
		if target == "" {
			continue
		}

		mode := header.FileInfo().Mode()
		content := &readRecorder{reader: tarReader}
		switch header.Typeflag {
		case tar.TypeDir:
			err = destRoot.MkdirAll(target, mode.Perm())
		case tar.TypeSymlink:
			// Kept as it is: the venv links to what the runner image has, at the
			// absolute path it has it.
			if err = destRoot.MkdirAll(path.Dir(target), 0755); err == nil {
				err = destRoot.Symlink(header.Linkname, target)
			}
		case tar.TypeReg:
			if err = destRoot.MkdirAll(path.Dir(target), 0755); err == nil {
				err = writeReleaseFile(destRoot, target, mode.Perm(), content)
			}
		default:
			slog.Warn("skipping the release entry", slog.String("name", header.Name), slog.String("type", string(header.Typeflag)))
		}
		// A file cut short is the fault of the archive, not of the extraction.
		if content.err != nil {
			return archiveReadError(archive, content.err)
		}
		if err != nil {
			return withKind(ErrExtraction, fmt.Errorf("failed to extract %s: %w", header.Name, err))
		}
	}
}

// readRecorder keeps the read error, to tell it apart from the write errors of a copy.
type readRecorder struct {
	reader io.Reader
	err    error
}

func (r *readRecorder) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

// readReleaseManifest reads the manifest of a release that is extracted but not yet
// installed, which is what says whether the folder is a release at all.
func readReleaseManifest(releaseDir *paths.Path) (ReleaseManifest, error) {
	content, err := releaseDir.Join(app.ReleaseManifestFileName).ReadFile()
	if err != nil {
		return ReleaseManifest{}, fmt.Errorf("it carries no release manifest, it is not a release")
	}
	var manifest ReleaseManifest
	if err := yaml.Unmarshal(content, &manifest); err != nil {
		return ReleaseManifest{}, fmt.Errorf("cannot read the release manifest: %w", err)
	}
	if manifest.Name == "" || manifest.Target == "" {
		return ReleaseManifest{}, fmt.Errorf("its release manifest states no name or no target")
	}
	return manifest, nil
}

func writeReleaseFile(destRoot *os.Root, target string, perm os.FileMode, content io.Reader) error {
	file, err := destRoot.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, content); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}
