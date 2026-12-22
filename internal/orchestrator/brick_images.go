// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/arduino/go-paths-helper"
	"github.com/docker/cli/cli/command"
	"github.com/moby/moby/api/types/container"
	dockerClient "github.com/moby/moby/client"
	"go.bug.st/downloader/v3"
	"go.bug.st/f"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// BrickImages returns the images the brick runs on the board: the ones of its compose file and
// of the services it requires.
func BrickImages(brick bricksindex.Brick, servicesIndex *servicesindex.ServicesIndex) ([]string, error) {
	images, err := brickComposeImages(brick)
	if err != nil {
		return nil, err
	}
	for _, r := range brick.RequiresServices {
		service, ok := servicesIndex.FindServiceByID(r.ID)
		if !ok {
			slog.Warn("service required by brick not found", "service_id", r.ID, "brick_id", brick.ID)
			continue
		}
		if composeFile, ok := service.GetComposeFile(); ok {
			serviceImages, err := composeImages(composeFile)
			if err != nil {
				return nil, fmt.Errorf("invalid compose file of the service %s: %w", r.ID, err)
			}
			images = append(images, serviceImages...)
		}
	}
	return f.Uniq(images), nil
}

func brickComposeImages(brick bricksindex.Brick) ([]string, error) {
	composeFile, ok := brick.GetComposeFile()
	if !ok {
		return nil, nil
	}
	images, err := composeImages(composeFile)
	if err != nil {
		return nil, fmt.Errorf("invalid compose file of the brick %s: %w", brick.ID, err)
	}
	return images, nil
}

// installedBrickImages returns the images of every installed version of the bricks installed
// from the bricks index. A version whose images cannot be read is skipped: it cannot run.
func installedBrickImages(bricksIndex *bricksindex.BricksIndex, servicesIndex *servicesindex.ServicesIndex) []string {
	var res []string
	for _, brick := range bricksIndex.AllInstalledBricks() {
		images, err := BrickImages(brick, servicesIndex)
		if err != nil {
			slog.Warn("cannot read the images of an installed brick", "brick", brick.ID+"@"+brick.Versions[0].Version, "error", err)
			continue
		}
		res = append(res, images...)
	}
	return res
}

// InstallBrick installs the release as bricksindex.Install does, pulling the images of the brick
// before it is installed: a brick whose images cannot be pulled is not installed.
func InstallBrick(
	ctx context.Context,
	docker command.Cli,
	downloadConfig downloader.Config,
	bricksDir *paths.Path,
	servicesIndex *servicesindex.ServicesIndex,
	brick *bricksindex.RemoteBrick,
	release *bricksindex.RemoteRelease,
	platform platform.Platform,
	onDownload func(downloaded, total int64),
	onPullLine func(string),
	onPullProgress func(label string, curr, total int64),
) (bricksindex.InstallResult, error) {
	pull := func(b bricksindex.Brick) error {
		return PullBrickImages(ctx, docker, servicesIndex, b, onPullLine, onPullProgress)
	}
	return bricksindex.Install(ctx, downloadConfig, bricksDir, brick, release, platform, onDownload, pull)
}

// PullBrickImages pulls the container images of a downloaded brick. A disk with no free space for
// them wraps bricksindex.ErrInsufficientStorage.
func PullBrickImages(
	ctx context.Context,
	docker command.Cli,
	servicesIndex *servicesindex.ServicesIndex,
	b bricksindex.Brick,
	onLine func(string),
	onProgress func(label string, curr, total int64),
) error {
	images, err := BrickImages(b, servicesIndex)
	if err != nil {
		return err
	}
	err = dockerhelper.PullImages(ctx, docker.Client(), images, onLine, onProgress)
	if errors.Is(err, dockerhelper.ErrOutOfSpace) {
		return outOfSpace{err}
	}
	return err
}

// outOfSpace is a docker error for a full disk that is also a bricksindex.ErrInsufficientStorage,
// with the message of docker alone.
type outOfSpace struct{ error }

func (e outOfSpace) Is(target error) bool { return target == bricksindex.ErrInsufficientStorage }
func (e outOfSpace) Unwrap() error        { return e.error }

// UninstallBrick uninstalls the brick as bricksindex.Uninstall does, unless a running app uses it,
// then removes the images of the uninstalled versions that nothing else on the board uses.
func UninstallBrick(
	ctx context.Context,
	docker command.Cli,
	cfg config.Configuration,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	modelsIndex *modelsindex.ModelsIndex,
	id string,
	version *semver.Version,
	warn func(string),
) (bricksindex.UninstallResult, error) {
	if err := CheckBrickNotInUse(ctx, docker, cfg, id, version); err != nil {
		return bricksindex.UninstallResult{}, err
	}
	images, err := ReadBrickImages(cfg, bricksIndex, id, version, warn)
	if err != nil {
		return bricksindex.UninstallResult{}, err
	}
	res, err := bricksindex.Uninstall(cfg.BricksDir(), id, version)
	RemoveBrickImages(ctx, docker, cfg, bricksIndex, servicesIndex, modelsIndex, images, res.Versions, warn)
	return res, err
}

// CheckBrickNotInUse returns ErrBrickInUse if a running app uses an installed version of the brick:
// the given one or, if version is nil, any of them.
func CheckBrickNotInUse(ctx context.Context, docker command.Cli, cfg config.Configuration, id string, version *semver.Version) error {
	installed, err := bricksindex.ListInstalledVersions(cfg.BricksDir(), id, version)
	if err != nil || len(installed) == 0 {
		return err
	}
	return checkBrickNotInUse(ctx, docker.Client(), cfg.BricksDir(), id, version)
}

// ReadBrickImages returns the images of the installed versions of the brick, by version: the given
// one or, if version is nil, all of them. A version whose images cannot be read is reported to warn.
func ReadBrickImages(cfg config.Configuration, bricksIndex *bricksindex.BricksIndex, id string, version *semver.Version, warn func(string)) (map[string][]string, error) {
	installed, err := bricksindex.ListInstalledVersions(cfg.BricksDir(), id, version)
	if err != nil || len(installed) == 0 {
		return nil, err
	}
	return installedBrickVersionsImages(bricksIndex, id, installed, warn), nil
}

// RemoveBrickImages removes the images of the uninstalled versions, from ReadBrickImages, that
// nothing else on the board uses. An image that cannot be removed is reported to warn and left on
// the board.
func RemoveBrickImages(
	ctx context.Context,
	docker command.Cli,
	cfg config.Configuration,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	modelsIndex *modelsindex.ModelsIndex,
	imagesByVersion map[string][]string,
	uninstalled []string,
	warn func(string),
) {
	var images []string
	for _, v := range uninstalled {
		images = append(images, imagesByVersion[v]...)
	}
	if len(images) > 0 {
		removeUnusedImages(ctx, docker.Client(), cfg, bricksIndex, servicesIndex, modelsIndex, f.Uniq(images), warn)
	}
}

// installedBrickVersionsImages returns the images of the compose files of the given installed
// versions of the brick, by version. The images of the required services are ours, and the
// system cleanup removes them once nothing needs them.
func installedBrickVersionsImages(bricksIndex *bricksindex.BricksIndex, id string, versions []*semver.Version, warn func(string)) map[string][]string {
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
		images, err := brickComposeImages(brick)
		if err != nil {
			warn(fmt.Sprintf("the images of %s@%s are not removed: %v", id, brick.Versions[0].Version, err))
			continue
		}
		res[brick.Versions[0].Version] = images
	}
	return res
}

var ErrBrickInUse = bricksindex.ErrBrickInUse

// checkBrickNotInUse returns ErrBrickInUse if a running app mounts the given version of the brick
// or, if version is nil, any of its versions. The mounts tell the version an app started with,
// which an unpinned brick may no longer resolve to.
func checkBrickNotInUse(ctx context.Context, docker dockerClient.APIClient, bricksDir *paths.Path, id string, version *semver.Version) error {
	namespace, name, ok := strings.Cut(id, ":")
	if !ok {
		// Uninstall reports the invalid id.
		return nil
	}
	brickDir := bricksDir.Join(namespace, name).String() + string(filepath.Separator)
	containers, err := dockerhelper.Containers(ctx, docker, DockerAppLabel+"=true")
	if err != nil {
		return fmt.Errorf("checking the apps that use the brick %s: %w", id, err)
	}
	for _, c := range containers {
		if c.State != container.StateRunning && c.State != container.StateRestarting && c.State != container.StatePaused {
			continue
		}
		for _, m := range c.Mounts {
			rel, found := strings.CutPrefix(m.Source, brickDir)
			if !found {
				continue
			}
			mounted, _, _ := strings.Cut(rel, string(filepath.Separator))
			// Compared as semver: the version 1.2 is the one installed in the folder 1.2.0.
			if version != nil {
				if v, err := semver.Parse(mounted); err != nil || !v.Equal(version) {
					continue
				}
			}
			return fmt.Errorf("%w: %s@%s is used by the app at %s, stop the app first", ErrBrickInUse, id, mounted, c.Labels[DockerAppPathLabel])
		}
	}
	return nil
}

// removeUnusedImages removes the images that nothing on the board may run.
func removeUnusedImages(
	ctx context.Context,
	docker dockerClient.APIClient,
	cfg config.Configuration,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	modelsIndex *modelsindex.ModelsIndex,
	images []string,
	warn func(string),
) {
	inUse, err := imagesInUse(cfg, bricksIndex, servicesIndex, modelsIndex)
	if err != nil {
		warn(fmt.Sprintf("the images of the brick are not removed: %v", err))
		return
	}
	// The same image can be named by different references: a tag, a digest, or both.
	idsInUse, err := imageIDs(ctx, docker, inUse)
	if err != nil {
		warn(fmt.Sprintf("the images of the brick are not removed: %v", err))
		return
	}
	for _, image := range images {
		id, err := dockerhelper.ImageID(ctx, docker, image)
		if err != nil {
			warn(err.Error())
			continue
		}
		if id == "" || idsInUse[id] {
			continue
		}
		if err := dockerhelper.RemoveImageIfUnused(ctx, docker, image); err != nil {
			warn(err.Error())
		}
	}
}

// imagesInUse returns the images that something on the board may run: the python image, the
// images of the models, of the bricks, every installed version included, of their services, and
// of the installed releases.
func imagesInUse(cfg config.Configuration, bricksIndex *bricksindex.BricksIndex, servicesIndex *servicesindex.ServicesIndex, modelsIndex *modelsindex.ModelsIndex) ([]string, error) {
	images := []string{cfg.PythonImage}
	images = append(images, modelsIndex.Handlers.GetDockerImages()...)
	for _, brick := range bricksIndex.ListBricks() {
		brickImages, err := BrickImages(brick, servicesIndex)
		if err != nil {
			return nil, err
		}
		images = append(images, brickImages...)
	}
	images = append(images, installedBrickImages(bricksIndex, servicesIndex)...)
	// A release that cannot be read may run any image.
	releaseImages, err := getReleaseImages(cfg)
	if err != nil {
		return nil, err
	}
	return append(images, releaseImages...), nil
}

// imageIDs returns the ids of the images the engine has among the given ones.
func imageIDs(ctx context.Context, docker dockerClient.APIClient, images []string) (map[string]bool, error) {
	ids := map[string]bool{}
	for _, image := range f.Uniq(images) {
		id, err := dockerhelper.ImageID(ctx, docker, image)
		if err != nil {
			return nil, err
		}
		if id != "" {
			ids[id] = true
		}
	}
	return ids, nil
}
