// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package appbook

import (
	"fmt"

	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

// InstalledBrickImages returns the images of the compose files of the installed versions of the
// brick, by version: the given one or, if version is nil, all of them. A version whose images
// cannot be read is reported to warn. They are read before an uninstall deletes the files.
// The images of the required services are ours, and the system cleanup removes them once
// nothing needs them.
func InstalledBrickImages(cfg config.Configuration, bricksIndex *bricksindex.BricksIndex, id string, version *semver.Version, warn func(string)) (map[string][]string, error) {
	versions, err := bricksindex.ListInstalledVersions(cfg.BricksDir(), id, version)
	if err != nil || len(versions) == 0 {
		return nil, err
	}
	// The versions are the names of the folders of the installed versions, as the installed bricks report them.
	wanted := map[string]bool{}
	for _, v := range versions {
		wanted[v.String()] = true
	}
	res := map[string][]string{}
	for _, brick := range bricksIndex.AllInstalledBricks() {
		if brick.ID != id || !wanted[brick.Versions[0].Version] {
			continue
		}
		images, err := brick.ComposeImages()
		if err != nil {
			warn(fmt.Sprintf("the images of %s@%s are not removed: %v", id, brick.Versions[0].Version, err))
			continue
		}
		res[brick.Versions[0].Version] = images
	}
	return res, nil
}
