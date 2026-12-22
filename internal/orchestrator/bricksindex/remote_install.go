// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/arduino/go-paths-helper"
	"go.bug.st/downloader/v3"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/helpers"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/pkg/x/diskusage"
)

const (
	brickConfigFileName = "brick_config.yaml"
	// Temporary folders start with a dot, which no namespace can, so they never clash with a brick.
	installTempPrefix   = ".install-"
	uninstallTempPrefix = ".uninstall-"
)

var (
	ErrBrickNotFound       = errors.New("brick not found in the bricks index")
	ErrReleaseNotFound     = errors.New("brick version not found in the bricks index")
	ErrUnsupportedBoard    = errors.New("brick not supported by this board")
	ErrInsufficientStorage = errors.New("not enough disk space to install the brick")
)

// ParseBrickReference splits a reference in the form ID[@VERSION]. The version is nil
// when the reference does not have one.
func ParseBrickReference(ref string) (id string, version *semver.Version, err error) {
	id, versionString, hasVersion := strings.Cut(ref, "@")
	if err := ValidateBrickID(id); err != nil {
		return "", nil, fmt.Errorf("invalid brick reference %q: expected NAMESPACE:NAME[@VERSION]", ref)
	}
	if !hasVersion {
		return id, nil, nil
	}
	version, err = ParseBrickVersion(versionString)
	if err != nil {
		return "", nil, fmt.Errorf("invalid brick reference %q: %w", ref, err)
	}
	return id, version, nil
}

// ValidateBrickID returns an error if id is not in the form NAMESPACE:NAME, each part made of
// lowercase letters, digits and underscores, starting with a letter.
func ValidateBrickID(id string) error {
	_, _, err := splitBrickID(id)
	return err
}

// ParseBrickVersion parses the version of a brick. Unlike semver.Parse, it rejects an empty string.
func ParseBrickVersion(version string) (*semver.Version, error) {
	if version == "" {
		return nil, errors.New("missing version")
	}
	return semver.Parse(version)
}

// FindBrick returns the brick with the given id.
func (idx *RemoteIndex) FindBrick(id string) (*RemoteBrick, error) {
	bricks := idx.bricks()
	for i := range bricks {
		if bricks[i].ID == id {
			return &bricks[i], nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrBrickNotFound, id)
}

// FindBrickRelease returns the brick with the given id and its release to install.
// The release must support the board.
func (idx *RemoteIndex) FindBrickRelease(id string, version *semver.Version, platform platform.Platform) (*RemoteBrick, *RemoteRelease, error) {
	brick, err := idx.FindBrick(id)
	if err != nil {
		return nil, nil, err
	}
	if version != nil {
		release, err := brick.FindRelease(version, platform)
		if err != nil {
			return nil, nil, err
		}
		return brick, release, nil
	}
	latest := brick.latestRelease()
	if latest == nil {
		return nil, nil, fmt.Errorf("%w: %s has no releases", ErrReleaseNotFound, id)
	}
	if !latest.SupportsBoard(platform) {
		return nil, nil, fmt.Errorf("%w: the latest version of %s, %s, does not support %s", ErrUnsupportedBoard, id, latest.Version, platform.BoardName)
	}
	return brick, latest, nil
}

// latestRelease returns the release with the highest version, whatever the boards it supports,
// or nil if the brick has no releases.
func (b *RemoteBrick) latestRelease() *RemoteRelease {
	var latest *RemoteRelease
	for i := range b.Releases {
		if r := &b.Releases[i]; latest == nil || r.Version.GreaterThan(latest.Version) {
			latest = r
		}
	}
	return latest
}

// FindRelease returns the release with the given version or, if version is nil,
// the latest release that supports the board of platform.
func (b *RemoteBrick) FindRelease(version *semver.Version, platform platform.Platform) (*RemoteRelease, error) {
	if version == nil {
		if latest := b.Latest(platform); latest != nil {
			return latest, nil
		}
		return nil, fmt.Errorf("%w: no release of %s supports %s", ErrUnsupportedBoard, b.ID, platform.BoardName)
	}
	for i := range b.Releases {
		r := &b.Releases[i]
		if !r.Version.Equal(version) {
			continue
		}
		if !r.SupportsBoard(platform) {
			return nil, fmt.Errorf("%w: %s@%s does not support %s", ErrUnsupportedBoard, b.ID, version, platform.BoardName)
		}
		return r, nil
	}
	return nil, fmt.Errorf("%w: %s@%s", ErrReleaseNotFound, b.ID, version)
}

// Latest returns the release with the highest version that supports the board of platform,
// or nil if there is none.
func (b *RemoteBrick) Latest(platform platform.Platform) *RemoteRelease {
	var latest *RemoteRelease
	for i := range b.Releases {
		r := &b.Releases[i]
		if r.SupportsBoard(platform) && (latest == nil || r.Version.GreaterThan(latest.Version)) {
			latest = r
		}
	}
	return latest
}

// SupportedReleases returns the releases that support the board of platform, sorted by version.
func (b *RemoteBrick) SupportedReleases(platform platform.Platform) []*RemoteRelease {
	var res []*RemoteRelease
	for i := range b.Releases {
		if b.Releases[i].SupportsBoard(platform) {
			res = append(res, &b.Releases[i])
		}
	}
	slices.SortFunc(res, func(a, b *RemoteRelease) int { return a.Version.CompareTo(b.Version) })
	return res
}

// splitBrickID returns the namespace and the name of the brick, checking that both can be used as folder names.
func splitBrickID(id string) (namespace, name string, err error) {
	namespace, name, err = ParseBrickID(id)
	if err != nil || !validBrickIDPart.MatchString(namespace) || !validBrickIDPart.MatchString(name) {
		return "", "", fmt.Errorf("invalid brick id %q: expected NAMESPACE:NAME, each made of lowercase letters, digits and underscores, starting with a letter", id)
	}
	return namespace, name, nil
}

// installPath returns the folder where the given version of the brick is installed in bricksDir.
// The id must be valid.
func installPath(bricksDir *paths.Path, id string, version *semver.Version) *paths.Path {
	namespace, name, _ := ParseBrickID(id)
	return bricksDir.Join(namespace, name, version.String())
}

type InstallResult struct {
	Path *paths.Path
	// AlreadyInstalled is true when the release was found installed and nothing was done.
	AlreadyInstalled bool
}

// Install downloads the release of the brick and installs it in bricksDir. If prepare is not nil,
// required containers are installed. The brick and the release must come from a validated index.
func Install(ctx context.Context, config downloader.Config, bricksDir *paths.Path, brick *RemoteBrick, release *RemoteRelease, platform platform.Platform, progress func(downloaded, total int64), prepare func(Brick) error) (InstallResult, error) {
	ref := brick.ID + "@" + release.Version.String()
	expectedHash, err := hex.DecodeString(release.Hash)
	if err != nil {
		return InstallResult{}, err
	}
	brickPath := installPath(bricksDir, brick.ID, release.Version)
	if err := bricksDir.MkdirAll(); err != nil {
		return InstallResult{}, fmt.Errorf("creating bricks directory: %w", err)
	}
	if brickPath.Exist() {
		return InstallResult{Path: brickPath, AlreadyInstalled: true}, nil
	}

	// Created in bricksDir so that the final rename does not cross filesystems.
	tempDir, err := paths.MkTempDir(bricksDir.String(), installTempPrefix)
	if err != nil {
		return InstallResult{}, fmt.Errorf("creating temporary directory: %w", err)
	}
	defer func() { _ = tempDir.RemoveAll() }()

	archivePath := tempDir.Join("archive.zip")
	if err := checkFreeSpace(bricksDir, uint64(release.Size)); err != nil { // nolint:gosec // the index validation checks that the size is positive
		return InstallResult{}, fmt.Errorf("downloading brick %s: %w", ref, err)
	}
	var downloadProgress func(int64)
	if progress != nil {
		var reported helpers.LastPercent
		downloadProgress = func(downloaded int64) {
			if reported.Moved(downloaded, release.Size) {
				progress(downloaded, release.Size)
			}
		}
	}
	if err := downloadArchive(ctx, config, release, archivePath, expectedHash, downloadProgress); err != nil {
		return InstallResult{}, fmt.Errorf("downloading brick %s: %w", ref, err)
	}

	extractDir := tempDir.Join("extract")
	if err := extractDir.Mkdir(); err != nil {
		return InstallResult{}, fmt.Errorf("creating temporary directory: %w", err)
	}
	if err := extractZip(archivePath, extractDir); err != nil {
		return InstallResult{}, fmt.Errorf("extracting brick %s: %w", ref, err)
	}
	brickDir, err := releaseRoot(extractDir)
	if err != nil {
		return InstallResult{}, fmt.Errorf("brick %s: %w", ref, err)
	}
	if prepare != nil {
		namespace, brickName, _ := ParseBrickID(brick.ID)
		extracted, err := loadInstalledBrick(platform, brickDir, namespace, brickName)
		if err != nil {
			return InstallResult{}, fmt.Errorf("brick %s: %w", ref, err)
		}
		extracted.Versions = []BrickVersion{{Version: release.Version.String(), Installed: true}}
		if err := prepare(extracted); err != nil {
			return InstallResult{}, fmt.Errorf("installing brick %s: %w", ref, err)
		}
	}

	if err := brickPath.Parent().MkdirAll(); err != nil {
		return InstallResult{}, fmt.Errorf("creating brick directory: %w", err)
	}
	fatomic.Sync()
	if err := brickDir.Rename(brickPath); err != nil {
		// Another install of the same release finished first.
		if brickPath.Exist() {
			return InstallResult{Path: brickPath, AlreadyInstalled: true}, nil
		}
		return InstallResult{}, fmt.Errorf("installing brick %s: %w", ref, err)
	}
	fatomic.Sync()

	return InstallResult{Path: brickPath}, nil
}

// checkFreeSpace returns ErrInsufficientStorage if the filesystem of dir has less than required bytes free.
func checkFreeSpace(dir *paths.Path, required uint64) error {
	stat, err := diskusage.Get(dir.String())
	if err != nil {
		return fmt.Errorf("reading free disk space: %w", err)
	}
	if required > stat.Free {
		return fmt.Errorf("%w: %d bytes needed, %d bytes free", ErrInsufficientStorage, required, stat.Free)
	}
	return nil
}

// downloadArchive downloads the archive of the release into dest and checks its size and hash.
func downloadArchive(ctx context.Context, config downloader.Config, release *RemoteRelease, dest *paths.Path, expectedHash []byte, progress func(int64)) error {
	if err := downloadFile(ctx, config, release.URL, dest.String(), release.Size, release.Size, progress); err != nil {
		return err
	}
	file, err := dest.Open()
	if err != nil {
		return err
	}
	defer file.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, file)
	if err != nil {
		return err
	}
	if size != release.Size {
		return fmt.Errorf("size mismatch: expected %d bytes, got %d", release.Size, size)
	}
	if actual := hasher.Sum(nil); !bytes.Equal(actual, expectedHash) {
		return fmt.Errorf("SHA-256 mismatch: expected %x, got %x", expectedHash, actual)
	}
	return nil
}

// extractZip extracts the archive into destDir. The archive is trusted, as the registry checks
// it and its hash has been verified.
func extractZip(archive *paths.Path, destDir *paths.Path) error {
	reader, err := zip.OpenReader(archive.String())
	if err != nil {
		return fmt.Errorf("invalid archive: %w", err)
	}
	defer reader.Close()

	var extractedSize uint64
	for _, f := range reader.File {
		extractedSize += f.UncompressedSize64
	}
	if err := checkFreeSpace(destDir, extractedSize); err != nil {
		return err
	}
	// Writing through a root prevents any entry from escaping destDir.
	destRoot, err := os.OpenRoot(destDir.String())
	if err != nil {
		return err
	}
	defer destRoot.Close()

	for _, f := range reader.File {
		mode := f.Mode()
		switch {
		case mode.IsDir():
			err = destRoot.MkdirAll(f.Name, 0o755)
		case mode.IsRegular():
			err = extractFile(destRoot, f)
		default:
			return fmt.Errorf("unsupported entry %s: only files and folders are allowed", f.Name)
		}
		if err != nil {
			return fmt.Errorf("extracting %s: %w", f.Name, err)
		}
	}
	return nil
}

// releaseRoot returns the folder of the extracted release that contains src/: the archive
// has it at its root (as git archive makes it) or inside a single root folder.
func releaseRoot(extractDir *paths.Path) (*paths.Path, error) {
	if extractDir.Join(releaseSrcDir).IsDir() {
		return extractDir, nil
	}
	entries, err := extractDir.ReadDir()
	if err != nil {
		return nil, err
	}
	if len(entries) == 1 && entries[0].Join(releaseSrcDir).IsDir() {
		return entries[0], nil
	}
	return nil, fmt.Errorf("the archive does not contain a %s folder, at its root or inside a single root folder", releaseSrcDir)
}

func extractFile(destRoot *os.Root, f *zip.File) error {
	if err := destRoot.MkdirAll(path.Dir(f.Name), 0o755); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := destRoot.OpenFile(f.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	defer dst.Close()
	if _, err := io.Copy(dst, src); err != nil { // nolint:gosec // the archive is trusted: the registry checks it and its hash is verified
		return err
	}
	return dst.Close()
}
