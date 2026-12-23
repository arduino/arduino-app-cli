// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/platform"
)

// Loader loads the bricks index of a board, or the one of a release.
type Loader struct {
	platform   platform.Platform
	builtIn    []Brick
	bricksDir  *paths.Path
	remoteDir  *paths.Path
	releaseDir *paths.Path
}

// NewLoader returns the loader of the bricks for platform: including built-in ones, the ones
// installed from the bricks index and the remote bricks index saved in remoteDir.
func NewLoader(platform platform.Platform, assetDir, bricksDir, remoteDir *paths.Path) (*Loader, error) {
	builtIn, err := loadBuiltInBricks(platform, assetDir)
	if err != nil {
		return nil, err
	}
	return &Loader{platform: platform, builtIn: builtIn, bricksDir: bricksDir, remoteDir: remoteDir}, nil
}

// NewReleaseLoader returns the loader of the bricks a release froze.
func NewReleaseLoader(platform platform.Platform, dir, bricksDir *paths.Path) (*Loader, error) {
	loader, err := NewLoader(platform, dir, bricksDir, nil)
	if err != nil {
		return nil, err
	}
	// Load cannot fail: the frozen configs are checked here.
	if _, err := loadFrozenBricks(platform, dir); err != nil {
		return nil, err
	}
	loader.releaseDir = dir
	return loader, nil
}

// Load returns the bricks index as it is now: a brick installed later is in the index of the next Load.
// The same holds for the remote bricks index, if it is updated later.
func (l *Loader) Load() *BricksIndex {
	index := &BricksIndex{
		BuiltInBricks: l.builtIn,
		installed:     loadInstalledBricks(l.platform, l.bricksDir),
		installedDir:  l.bricksDir,
		remote:        loadRemoteBricks(l.remoteDir),
		platform:      l.platform,
	}
	if l.releaseDir != nil {
		frozen, err := loadFrozenBricks(l.platform, l.releaseDir)
		if err != nil {
			slog.Warn("cannot read the bricks the release froze", "error", err)
		}
		index.frozenBricks = frozen
		index.remote = loadFrozenRemoteBricks(l.releaseDir)
	}
	return index
}

// loadBuiltInBricks reads the bricks list in path, keeping the bricks that support the board.
func loadBuiltInBricks(platform platform.Platform, path *paths.Path) ([]Brick, error) {
	file := path.Join(bricksListFileName)
	if file.NotExist() {
		slog.Info("bricks list not found, using an empty index", slog.String("path", file.String()))
		return nil, nil
	}
	content, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer content.Close()
	yamlIndex, err := unmarshalBricksIndex(content)
	if err != nil {
		return nil, err
	}

	for i := range yamlIndex.Bricks {
		namespace, brickName, err := ParseBrickID(yamlIndex.Bricks[i].ID)
		if err != nil {
			return nil, err
		}
		yamlIndex.Bricks[i].Source = BuiltIn
		yamlIndex.Bricks[i].Namespace = namespace
		yamlIndex.Bricks[i].FullPath = path
		yamlIndex.Bricks[i].ReadmeFile = path.Join("docs", namespace, brickName, "README.md")
		yamlIndex.Bricks[i].ExamplesPath = path.Join("examples", namespace, brickName)
		yamlIndex.Bricks[i].DocsAPIPath = path.Join("api-docs", namespace, "app_bricks", brickName, "API.md")
		yamlIndex.Bricks[i].applyPlatform(platform, path.Join("compose", namespace, brickName))
	}

	return slices.DeleteFunc(yamlIndex.Bricks, func(brick Brick) bool {
		return !brick.SupportsBoard(platform)
	}), nil
}

func unmarshalBricksIndex(content io.Reader) (*YamlBricksIndex, error) {
	var index YamlBricksIndex
	if err := yaml.NewDecoder(content).Decode(&index); err != nil {
		return nil, err
	}
	return &index, nil
}

// LoadBrickDir loads the brick whose brick_config.yaml is in dir.
func LoadBrickDir(platform platform.Platform, dir *paths.Path) (Brick, error) {
	data, err := dir.Join(brickConfigFileName).ReadFile()
	if err != nil {
		return Brick{}, err
	}
	var brick Brick
	if err := yaml.Unmarshal(data, &brick); err != nil {
		return Brick{}, fmt.Errorf("invalid %s: %w", brickConfigFileName, err)
	}
	brick.FullPath = dir
	brick.ReadmeFile = dir.Join("README.md")
	brick.ExamplesPath = dir.Join("examples")
	brick.DocsAPIPath = dir.Join("docs", "API.md")
	brick.applyPlatform(platform, dir)
	return brick, nil
}

// loadInstalledBricks reads every installed version of every brick installed in bricksDir,
// whatever the boards it supports, sorted by id and version. Versions that are not valid installed
// bricks are skipped. A nil bricksDir has no installed bricks.
func loadInstalledBricks(platform platform.Platform, bricksDir *paths.Path) []Brick {
	var res []Brick
	for _, id := range installedIDs(bricksDir) {
		namespace, name, _ := splitBrickID(id) // installedIDs returns valid ids only
		nameDir := bricksDir.Join(namespace, name)
		versions, err := installedVersions(nameDir)
		if err != nil {
			slog.Warn("cannot read the installed bricks", "error", err)
			continue
		}
		for _, version := range versions {
			brickDir := nameDir.Join(version.String())
			brick, err := loadInstalledBrick(platform, brickDir, namespace, name)
			if err != nil {
				slog.Warn("skipping invalid installed brick", "path", brickDir, "error", err)
				continue
			}
			brick.Version = version.String()
			res = append(res, brick)
		}
	}
	return res
}

// installedIDs returns the ids of the bricks installed in bricksDir, sorted.
func installedIDs(bricksDir *paths.Path) []string {
	if bricksDir == nil || bricksDir.NotExist() {
		return nil
	}
	namespaceDirs, err := bricksDir.ReadDir(paths.FilterDirectories())
	if err != nil {
		slog.Warn("cannot read the installed bricks", "error", err)
		return nil
	}
	var res []string
	for _, namespaceDir := range namespaceDirs {
		nameDirs, err := namespaceDir.ReadDir(paths.FilterDirectories())
		if err != nil {
			slog.Warn("cannot read the installed bricks", "error", err)
			continue
		}
		for _, nameDir := range nameDirs {
			// The temporary folders of install and uninstall are not valid ids, so they are skipped.
			id := namespaceDir.Base() + ":" + nameDir.Base()
			if _, _, err := splitBrickID(id); err == nil {
				res = append(res, id)
			}
		}
	}
	slices.Sort(res)
	return res
}

// ListInstalledVersions returns all the versions of the brick installed in bricksDir,
// or the given version only, if version is not nil.
func ListInstalledVersions(bricksDir *paths.Path, id string, version *semver.Version) ([]*semver.Version, error) {
	namespace, name, err := splitBrickID(id)
	if err != nil {
		return nil, err
	}
	versions, err := installedVersions(bricksDir.Join(namespace, name))
	if err != nil {
		return nil, err
	}
	if version != nil {
		versions = slices.DeleteFunc(versions, func(v *semver.Version) bool { return !v.Equal(version) })
	}
	return versions, nil
}

// installedVersions returns the versions installed in the folder of a brick, sorted from the oldest.
// Folders that install could not have created are skipped.
func installedVersions(nameDir *paths.Path) ([]*semver.Version, error) {
	if nameDir.NotExist() {
		return nil, nil
	}
	entries, err := nameDir.ReadDir(paths.FilterDirectories())
	if err != nil {
		return nil, fmt.Errorf("reading installed bricks: %w", err)
	}
	var versions []*semver.Version
	for _, entry := range entries {
		v, err := semver.Parse(entry.Base())
		// semver.Parse accepts an empty string, but a folder name is never empty.
		if err != nil {
			continue
		}
		versions = append(versions, v)
	}
	slices.SortFunc(versions, func(a, b *semver.Version) int { return a.CompareTo(b) })
	return versions, nil
}

const (
	releaseSrcDir      = "src"
	releaseDocsDir     = "docs"
	releaseExamplesDir = "examples"
)

// loadInstalledBrick loads the release in brickDir: the brick is in src/<namespace>/<name>.
func loadInstalledBrick(platform platform.Platform, brickDir *paths.Path, namespace, name string) (Brick, error) {
	brick, err := LoadBrickDir(platform, brickDir.Join(releaseSrcDir, namespace, name))
	if err != nil {
		return Brick{}, err
	}
	if id := namespace + ":" + name; brick.ID != id {
		return Brick{}, fmt.Errorf("%s declares id %q instead of %q", brickConfigFileName, brick.ID, id)
	}
	brick.Source = Index
	brick.Namespace = namespace
	brick.ExamplesPath = brickDir.Join(releaseExamplesDir)
	brick.DocsAPIPath = brickDir.Join(releaseDocsDir, "API.md")
	return brick, nil
}

// loadRemoteBricks reads the bricks of the remote bricks index saved in dir. A nil dir, or an
// index that was never downloaded or cannot be read, has no bricks.
func loadRemoteBricks(dir *paths.Path) []RemoteBrick {
	if dir == nil {
		return nil
	}
	index, err := LoadRemoteIndex(dir)
	if err != nil {
		if !errors.Is(err, ErrIndexNotFound) {
			slog.Warn("cannot read the bricks index", "error", err)
		}
		return nil
	}
	return index.Bricks
}
