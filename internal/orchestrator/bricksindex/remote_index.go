// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"slices"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/codeclysm/extract/v4"
	"go.bug.st/downloader/v3"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/internal/security"
)

const RemoteIndexFileName = "brick-index.json"

const RemoteIndexMaxAge = time.Hour

var ErrIndexNotFound = errors.New("bricks index not found, run 'arduino-app-cli brick update-index' to download it")

var validBrickIDPart = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type RemoteIndex struct {
	Bricks []RemoteBrick `json:"bricks"`

	// dir is the folder of the saved index, nil if the index is not read from disk. When set,
	// the index is read on every query, so an index updated after it is created is found too.
	dir *paths.Path
}

// NewRemoteIndex returns an index that reads the index saved in dir on every query.
// A missing or invalid saved index has no bricks.
func NewRemoteIndex(dir *paths.Path) *RemoteIndex {
	return &RemoteIndex{dir: dir}
}

// bricks returns the bricks of the index, reading them from dir if it is set.
func (idx *RemoteIndex) bricks() []RemoteBrick {
	if idx == nil {
		return nil
	}
	if idx.dir == nil {
		return idx.Bricks
	}
	saved, err := LoadRemoteIndex(idx.dir)
	if err != nil {
		if !errors.Is(err, ErrIndexNotFound) {
			slog.Warn("cannot read the bricks index", "error", err)
		}
		return nil
	}
	return saved.Bricks
}

// IsOrphan reports whether a brick installed from the index is no longer in it.
// Without an index to compare with (missing, invalid or empty), no brick is an orphan.
func (idx *RemoteIndex) IsOrphan(brick Brick) bool {
	bricks := idx.bricks()
	if len(bricks) == 0 {
		return false
	}
	return !slices.ContainsFunc(bricks, func(b RemoteBrick) bool { return b.ID == brick.ID })
}

// RemoteBrick is a brick in the bricks index, with its releases.
type RemoteBrick struct {
	ID          string          `json:"id"`
	Namespace   string          `json:"namespace"`
	Author      string          `json:"author"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	RepoURL     string          `json:"brick_repo,omitempty"`
	License     string          `json:"license,omitempty"`
	Releases    []RemoteRelease `json:"releases"`
}

// RemoteRelease is a release of a brick in the bricks index.
type RemoteRelease struct {
	Version *semver.Version `json:"version"`
	URL     string          `json:"url"`
	// Hash is the SHA-256 of the archive, in hex.
	Hash string `json:"hash"`
	Size int64  `json:"size"`
	// ReadmeURL is the web page of the README of the release, optional.
	ReadmeURL string `json:"readme_url,omitempty"`
	// SupportedBoards is empty when the release supports every board.
	SupportedBoards []string `json:"supported_boards,omitempty"`
}

// SupportsBoard reports whether the release can be used on the board of platform.
func (r RemoteRelease) SupportsBoard(platform platform.Platform) bool {
	return supportsBoard(r.SupportedBoards, platform)
}

// LoadRemoteIndex reads the index saved in dir. It returns ErrIndexNotFound if it was never downloaded.
func LoadRemoteIndex(dir *paths.Path) (*RemoteIndex, error) {
	data, err := dir.Join(RemoteIndexFileName).ReadFile()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrIndexNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("reading bricks index: %w", err)
	}
	return parseRemoteIndex(data)
}

func parseRemoteIndex(data []byte) (*RemoteIndex, error) {
	var index RemoteIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("decoding bricks index: %w", err)
	}
	if err := index.validate(); err != nil {
		return nil, fmt.Errorf("invalid bricks index: %w", err)
	}
	return &index, nil
}

// validate checks what the paths and the downloads are built from. The rest of the content of the
// index is trusted, as the registry checks it before publishing.
func (idx *RemoteIndex) validate() error {
	for _, b := range idx.Bricks {
		if err := b.validate(); err != nil {
			return err
		}
	}
	return nil
}

func (b RemoteBrick) validate() error {
	if err := b.validateID(); err != nil {
		return err
	}
	for _, r := range b.Releases {
		if err := r.validate(b.ID); err != nil {
			return err
		}
	}
	return nil
}

func (b RemoteBrick) validateID() error {
	namespace, _, err := splitBrickID(b.ID)
	if err != nil {
		return err
	}
	if namespace != b.Namespace {
		return fmt.Errorf("brick %q: namespace %q does not match its id", b.ID, b.Namespace)
	}
	return nil
}

func (r RemoteRelease) validate(id string) error {
	// semver.Parse accepts an empty string.
	if r.Version == nil || r.Version.String() == "" {
		return fmt.Errorf("brick %q: release with missing version", id)
	}
	ref := id + "@" + r.Version.String()
	if u, err := url.Parse(r.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("brick %s: invalid url %q", ref, r.URL)
	}
	if hash, err := hex.DecodeString(r.Hash); err != nil || len(hash) != sha256.Size {
		return fmt.Errorf("brick %s: invalid SHA-256 hash %q", ref, r.Hash)
	}
	if r.Size <= 0 {
		return fmt.Errorf("brick %s: invalid size %d", ref, r.Size)
	}
	return nil
}

// RemoteIndexIsRecent returns true if the index saved in dir was updated less than maxAge ago.
func RemoteIndexIsRecent(dir *paths.Path, maxAge time.Duration) bool {
	info, err := dir.Join(RemoteIndexFileName).Stat()
	return err == nil && time.Since(info.ModTime()) < maxAge
}

// LoadOrUpdateRemoteIndex returns the index saved in dir, downloading it from indexURL first when
// there is none, when it is broken or when it is older than RemoteIndexMaxAge. onUpdate, if not
// nil, is called before the download. If the download fails and a valid index is saved, that
// index is returned and onWarning, if not nil, is called with the reason.
func LoadOrUpdateRemoteIndex(ctx context.Context, config downloader.Config, indexRes *IndexResource, dir *paths.Path, onUpdate func(), onWarning func(string)) (*RemoteIndex, error) {
	saved, loadErr := LoadRemoteIndex(dir)
	if loadErr == nil && RemoteIndexIsRecent(dir, RemoteIndexMaxAge) {
		return saved, nil
	}
	if onUpdate != nil {
		onUpdate()
	}
	updated, err := UpdateRemoteIndex(ctx, config, indexRes, dir)
	if err == nil {
		return updated, nil
	}
	if loadErr != nil {
		return nil, err
	}
	if onWarning != nil {
		onWarning(fmt.Sprintf("cannot update the bricks index, using the saved one: %v", err))
	}
	return saved, nil
}

// IndexResource is a reference to a bricks index, published as a zstd-compressed tar archive that
// contains the index (RemoteIndexFileName) and, optionally, its detached GPG signature
// (RemoteIndexSignatureFileName). Other files in the archive are ignored.
type IndexResource struct {
	URL *url.URL
	// EnforceSignatureVerification accepts the index only if the archive contains its signature and
	// the signature is valid and made with the Arduino key. When false, the signature is ignored.
	EnforceSignatureVerification bool

	// publicKey replaces the Arduino key in the tests.
	publicKey []byte
}

// RemoteIndexSignatureFileName is the name of the detached signature of the index, in the archive
// and in the directory where the index is saved.
const RemoteIndexSignatureFileName = RemoteIndexFileName + ".sig"

// NewSignedIndexResource returns the resource of the index archive at archiveURL, which must contain
// the signature of the index made by Arduino.
func NewSignedIndexResource(archiveURL *url.URL) *IndexResource {
	return &IndexResource{URL: archiveURL, EnforceSignatureVerification: true}
}

func (res *IndexResource) verifySignature(target, signature *paths.Path) (bool, error) {
	if res.publicKey != nil {
		valid, _, err := security.VerifySignature(target, signature, bytes.NewReader(res.publicKey))
		return valid, err
	}
	valid, _, err := security.VerifyArduinoDetachedSignature(target, signature)
	return valid, err
}

// extractIndexArchive extracts the index and its signature from the archive into dir, ignoring the
// other files. It returns the paths of the index and of the signature; the signature is nil if the
// archive does not contain it.
func extractIndexArchive(ctx context.Context, archive, dir *paths.Path) (*paths.Path, *paths.Path, error) {
	if err := dir.MkdirAll(); err != nil {
		return nil, nil, err
	}
	f, err := archive.Open()
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	wanted := func(name string) string {
		if name = path.Clean(name); name == RemoteIndexFileName || name == RemoteIndexSignatureFileName {
			return name
		}
		return ""
	}
	if err := extract.Archive(ctx, f, dir.String(), wanted); err != nil {
		return nil, nil, fmt.Errorf("extracting the bricks index archive: %w", err)
	}

	// isFile reports whether dir contains the regular file name: a link in the archive is not accepted.
	isFile := func(name string) (bool, error) {
		info, err := dir.Join(name).Lstat()
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return false, nil
		case err != nil:
			return false, err
		case !info.Mode().IsRegular():
			return false, fmt.Errorf("%s in the bricks index archive is not a regular file", name)
		}
		return true, nil
	}
	if found, err := isFile(RemoteIndexFileName); err != nil {
		return nil, nil, err
	} else if !found {
		return nil, nil, fmt.Errorf("%s not found in the bricks index archive", RemoteIndexFileName)
	}
	var signaturePath *paths.Path
	if found, err := isFile(RemoteIndexSignatureFileName); err != nil {
		return nil, nil, err
	} else if found {
		signaturePath = dir.Join(RemoteIndexSignatureFileName)
	}
	return dir.Join(RemoteIndexFileName), signaturePath, nil
}

// UpdateRemoteIndex downloads the index archive from res and saves the index in dir, with its signature
// when it is verified. The index is saved only if it is valid and, when required by res, if its
// signature is valid.
func UpdateRemoteIndex(ctx context.Context, config downloader.Config, indexRes *IndexResource, dir *paths.Path) (*RemoteIndex, error) {
	if indexRes == nil || indexRes.URL == nil {
		return nil, errors.New("bricks index URL not configured, set ARDUINO_APP_CLI__BRICKS_INDEX_URL")
	}
	indexPath := dir.Join(RemoteIndexFileName)
	signaturePath := dir.Join(RemoteIndexSignatureFileName)
	if err := dir.MkdirAll(); err != nil {
		return nil, fmt.Errorf("creating bricks index directory: %w", err)
	}
	// Each update downloads to its own files, so concurrent updates do not need a lock.
	tmp, err := paths.MkTempDir(dir.String(), "."+RemoteIndexFileName+"-")
	if err != nil {
		return nil, fmt.Errorf("creating temporary directory: %w", err)
	}
	defer func() { _ = tmp.RemoveAll() }()

	tmpArchivePath := tmp.Join("index-archive")
	if err := downloadFile(ctx, config, indexRes.URL.String(), tmpArchivePath.String(), 0, 0, nil); err != nil {
		return nil, fmt.Errorf("updating bricks index: %w", err)
	}
	tmpIndexPath, tmpSignaturePath, err := extractIndexArchive(ctx, tmpArchivePath, tmp.Join("extracted"))
	if err != nil {
		return nil, fmt.Errorf("updating bricks index: %w", err)
	}

	var signature []byte
	if indexRes.EnforceSignatureVerification {
		if tmpSignaturePath == nil {
			return nil, fmt.Errorf("verifying the signature of the bricks index: missing signature")
		}
		if valid, err := indexRes.verifySignature(tmpIndexPath, tmpSignaturePath); err != nil {
			return nil, fmt.Errorf("verifying the signature of the bricks index: %w", err)
		} else if !valid {
			return nil, fmt.Errorf("the signature of the bricks index %s is not valid", indexRes.URL)
		}
		if signature, err = tmpSignaturePath.ReadFile(); err != nil {
			return nil, fmt.Errorf("updating bricks index signature: %w", err)
		}
	}

	data, err := tmpIndexPath.ReadFile()
	if err != nil {
		return nil, fmt.Errorf("updating bricks index: %w", err)
	}
	index, err := parseRemoteIndex(data)
	if err != nil {
		return nil, err
	}

	// The saved signature is kept for reference: the index is not verified again when it is loaded.
	if signature != nil {
		if err := fatomic.WriteFile(signaturePath.String(), signature, 0o644); err != nil {
			return nil, fmt.Errorf("saving bricks index signature: %w", err)
		}
	} else if err := signaturePath.Remove(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("removing old bricks index signature: %w", err)
	}
	if err := fatomic.WriteFile(indexPath.String(), data, 0o644); err != nil {
		return nil, fmt.Errorf("saving bricks index: %w", err)
	}
	return index, nil
}
