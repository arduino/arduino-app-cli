// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"errors"
	"fmt"

	"github.com/docker/cli/cli/command"
	"go.bug.st/downloader/v3"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// bricksUserAgent identifies the downloads of the bricks a start installs.
// TODO: add the version of the cli, as brick install and update-index do.
const bricksUserAgent = "arduino-app-cli"

// missingBricks returns the bricks of the app that are neither local nor built-in, and are not
// installed in the version the app pins or, for an unpinned brick, in any version. index is the
// one of the app.
func missingBricks(a app.ArduinoApp, index *bricksindex.BricksIndex) []app.Brick {
	var missing []app.Brick
	for _, brick := range a.Descriptor.Bricks {
		if !index.IsFromIndex(brick.ID) {
			continue
		}
		if !index.IsInstalled(brick.ID, brick.Version) {
			missing = append(missing, brick)
		}
	}
	return missing
}

// hasLocalBrickContainers tells if a local brick of the app runs its own containers.
func hasLocalBrickContainers(a app.ArduinoApp) bool {
	for _, brick := range a.LocalBricks {
		if _, ok := brick.GetComposeFile(); ok {
			return true
		}
	}
	return false
}

// ensureBricks installs the bricks of the app that are missing.
// When install is false, it will only check if there are missing bricks and return an ErrNotPrepared error.
func ensureBricks(
	ctx context.Context,
	docker command.Cli,
	cfg config.Configuration,
	servicesIndex *servicesindex.ServicesIndex,
	platform platform.Platform,
	a app.ArduinoApp,
	bricksLoader *bricksindex.Loader,
	index *bricksindex.BricksIndex,
	install bool,
	cb func(StreamMessage),
) error {
	missing := missingBricks(a, index)
	if len(missing) == 0 {
		return nil
	}
	if !install {
		return fmt.Errorf("%w: the brick %q is not installed", ErrNotPrepared, missing[0].Reference())
	}
	if err := loadOrUpdateRemoteIndex(ctx, bricksindex.DownloadConfig(bricksUserAgent), cfg, cb); err != nil {
		return fmt.Errorf("failed to install the bricks of the app: %w", err)
	}
	// The remote bricks index of the board, as it was just loaded or updated, is in a new load.
	if err := installBricks(ctx, docker, cfg, servicesIndex, bricksLoader.Load(), platform, missing, true, cb); err != nil {
		if errors.Is(err, bricksindex.ErrBrickNotFound) || errors.Is(err, bricksindex.ErrReleaseNotFound) {
			err = fmt.Errorf("%w: if it was published recently, run 'arduino-app-cli brick update-index'", err)
		}
		return fmt.Errorf("failed to install the bricks of the app: %w", err)
	}
	return nil
}

// installBricks installs the given bricks from the remote bricks index of index, in the version
// they are pinned to or, if they are not pinned, in the latest version that supports the board.
// With pullImages, the images of each brick are pulled before it is installed; without it,
// docker and servicesIndex are not used and may be nil.
func installBricks(
	ctx context.Context,
	docker command.Cli,
	cfg config.Configuration,
	servicesIndex *servicesindex.ServicesIndex,
	index *bricksindex.BricksIndex,
	platform platform.Platform,
	bricks []app.Brick,
	pullImages bool,
	cb func(StreamMessage),
) error {
	downloadConfig := bricksindex.DownloadConfig(bricksUserAgent)
	for _, brick := range bricks {
		var version *semver.Version
		if brick.Version != "" {
			var err error
			if version, err = semver.Parse(brick.Version); err != nil {
				return fmt.Errorf("invalid version %q for brick %q: %w", brick.Version, brick.ID, err)
			}
		}
		remoteBrick, err := index.FindRemoteBrick(brick.ID)
		var release *bricksindex.RemoteRelease
		if err == nil {
			release, err = remoteBrick.FindRelease(version, platform)
		}
		if err != nil {
			return err
		}

		cb(StreamMessage{data: fmt.Sprintf("installing the brick %s@%s", brick.ID, release.Version)})
		if pullImages {
			_, err = InstallBrick(ctx, docker, downloadConfig, cfg.BricksDir(), servicesIndex, remoteBrick, release, platform,
				nil, func(line string) { cb(StreamMessage{data: line}) }, nil)
		} else {
			_, err = bricksindex.Install(ctx, downloadConfig, cfg.BricksDir(), remoteBrick, release, platform, nil, nil)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// loadOrUpdateRemoteIndex makes sure the bricks index is saved on the board, for the next load of
// the bricks index to read it. It is downloaded when it is missing or broken, and updated when it
// is older than bricksindex.RemoteIndexMaxAge: if that update fails, the saved index is used.
func loadOrUpdateRemoteIndex(ctx context.Context, downloadConfig downloader.Config, cfg config.Configuration, cb func(StreamMessage)) error {
	dir := cfg.BricksIndexDir()
	update := func() error {
		cb(StreamMessage{data: "updating the bricks index"})
		_, err := bricksindex.UpdateRemoteIndex(ctx, downloadConfig, cfg.BricksIndex, dir)
		return err
	}

	if _, err := bricksindex.LoadRemoteIndex(dir); err != nil {
		return update()
	}
	if !bricksindex.RemoteIndexIsRecent(dir, bricksindex.RemoteIndexMaxAge) {
		if err := update(); err != nil {
			cb(StreamMessage{data: fmt.Sprintf("cannot update the bricks index, using the saved one: %v", err)})
		}
	}
	return nil
}
