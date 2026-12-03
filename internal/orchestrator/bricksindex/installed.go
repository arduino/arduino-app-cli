// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"fmt"
	"log/slog"
	"slices"

	"github.com/arduino/go-paths-helper"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/platform"
)

// installedBricks returns the installed bricks that support the board, sorted by id.
func (b *BricksIndex) installedBricks() []Brick {
	var res []Brick
	for _, id := range b.installedIDs() {
		if brick, found := b.findInstalledBrick(id); found {
			res = append(res, brick)
		}
	}
	return res
}

// AllInstalledBricks returns every installed version of every installed brick, whatever the
// boards it supports, sorted by id and version. Versions that are not valid installed bricks are skipped.
func (b *BricksIndex) AllInstalledBricks() []Brick {
	var res []Brick
	for _, id := range b.installedIDs() {
		namespace, name, _ := splitBrickID(id) // installedIDs returns valid ids only
		nameDir := b.installedDir.Join(namespace, name)
		versions, err := installedVersions(nameDir)
		if err != nil {
			slog.Warn("cannot read the installed bricks", "error", err)
			continue
		}
		for _, version := range versions {
			brickDir := nameDir.Join(version.String())
			brick, err := loadInstalledBrick(b.platform, brickDir, namespace, name)
			if err != nil {
				slog.Warn("skipping invalid installed brick", "path", brickDir, "error", err)
				continue
			}
			brick.Versions = []BrickVersion{{Version: version.String(), Installed: true}}
			res = append(res, brick)
		}
	}
	return res
}

// installedIDs returns the ids of the installed bricks, sorted.
func (b *BricksIndex) installedIDs() []string {
	if b.installedDir == nil || b.installedDir.NotExist() {
		return nil
	}
	namespaceDirs, err := b.installedDir.ReadDir(paths.FilterDirectories())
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

// findInstalledBrick returns the installed brick with every installed version that supports the board.
// The files are of the latest one. Versions that are not valid installed bricks are skipped.
func (b *BricksIndex) findInstalledBrick(id string) (Brick, bool) {
	namespace, name, err := splitBrickID(id)
	if b.installedDir == nil || err != nil {
		return Brick{}, false
	}
	nameDir := b.installedDir.Join(namespace, name)
	versions, err := installedVersions(nameDir)
	if err != nil {
		slog.Warn("cannot read the installed bricks", "error", err)
		return Brick{}, false
	}
	var res Brick
	var installed []BrickVersion
	for _, version := range slices.Backward(versions) {
		brickDir := nameDir.Join(version.String())
		brick, err := loadInstalledBrick(b.platform, brickDir, namespace, name)
		if err != nil {
			slog.Warn("skipping invalid installed brick", "path", brickDir, "error", err)
			continue
		}
		if !brick.SupportsBoard(b.platform) {
			continue
		}
		if installed == nil {
			res = brick
		}
		installed = append(installed, BrickVersion{Version: version.String(), Installed: true})
	}
	if installed == nil {
		return Brick{}, false
	}
	res.Versions = installed
	return res, true
}

// FindBrick returns the brick with the given id in the given version. Without a version, it is
// FindBrickByID; with a version, the brick is looked up among the bricks of the list that have
// a version, which a release froze, and then among the installed bricks, and an installed one is
// found only if that version is installed and supports the board. The bricks of the app and the
// built-in ones come first and have a single version: an installed copy never takes their place.
func (b *BricksIndex) FindBrick(id, version string) (*Brick, bool) {
	if version == "" {
		return b.FindBrickByID(id)
	}
	if !b.IsFromIndex(id) {
		return nil, false
	}
	v, err := semver.Parse(version)
	if err != nil {
		return nil, false
	}
	// The definition a release froze answers whether the board installed the brick or not.
	if idx := slices.IndexFunc(b.BuiltInBricks, func(brick Brick) bool {
		listed, err := semver.Parse(brick.Version())
		return brick.ID == id && brick.Version() != "" && err == nil && listed.Equal(v)
	}); idx != -1 {
		return &b.BuiltInBricks[idx], true
	}
	return b.findInstalledVersion(id, v)
}

// IsInstalled reports whether the brick is installed from the bricks index in the given
// version that supports the board or, without a version, in any version that supports it.
// Unlike FindBrick, the definitions a release froze do not count: they come without files.
func (b *BricksIndex) IsInstalled(id, version string) bool {
	if version == "" {
		_, found := b.findInstalledBrick(id)
		return found
	}
	v, err := semver.Parse(version)
	if err != nil {
		return false
	}
	_, found := b.findInstalledVersion(id, v)
	return found
}

// findInstalledVersion returns the installed brick in the given version, if it supports the board.
func (b *BricksIndex) findInstalledVersion(id string, v *semver.Version) (*Brick, bool) {
	namespace, name, err := splitBrickID(id)
	if b.installedDir == nil || err != nil {
		return nil, false
	}
	versions, err := ListInstalledVersions(b.installedDir, id, v)
	if err != nil {
		slog.Warn("cannot read the installed bricks", "error", err)
		return nil, false
	}
	if len(versions) == 0 {
		return nil, false
	}
	// The folder name is the installed version: 1.2 is the version installed in the folder 1.2.0.
	installed := versions[0]
	brickDir := installPath(b.installedDir, id, installed)
	brick, err := loadInstalledBrick(b.platform, brickDir, namespace, name)
	if err != nil {
		slog.Warn("skipping invalid installed brick", "path", brickDir, "error", err)
		return nil, false
	}
	if !brick.SupportsBoard(b.platform) {
		return nil, false
	}
	brick.Versions = []BrickVersion{{Version: installed.String(), Installed: true}}
	return &brick, true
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

// loadInstalledBrick loads the release in brickDir
func loadInstalledBrick(platform platform.Platform, brickDir *paths.Path, namespace, name string) (Brick, error) {
	brick, err := LoadBrickDir(platform, brickDir.Join(releaseSrcDir, name), namespace)
	if err != nil {
		return Brick{}, err
	}
	if id := namespace + ":" + name; brick.ID != id {
		return Brick{}, fmt.Errorf("%s declares id %q instead of %q", brickConfigFileName, brick.ID, id)
	}
	brick.Namespace = namespace
	brick.ExamplesPath = brickDir.Join(releaseExamplesDir)
	brick.DocsAPIPath = brickDir.Join(releaseDocsDir, "API.md")
	return brick, nil
}
