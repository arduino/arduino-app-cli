// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"
	"github.com/docker/compose/v5/pkg/api"
	"github.com/moby/moby/api/types/container"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// PrepareRelease downloads what an installed release needs to run: the bricks from the bricks
// index it is pinned to, the containers its frozen compose file names and the models it is wired with.
func PrepareRelease(
	ctx context.Context,
	docker command.Cli,
	arduinoApp app.ArduinoApp,
	prj *types.Project,
	cfg config.Configuration,
	plat platform.Platform,
	cb func(StreamMessage),
) error {
	if cb == nil {
		cb = func(StreamMessage) {}
	}
	if !arduinoApp.IsRelease() {
		return fmt.Errorf("%w: %q is not installed from a release", ErrBadRequest, arduinoApp.Name)
	}

	// The bricks first: the release does not ship them. Their containers are named by the
	// frozen compose file, and pulled with the others.
	if err := prepareReleaseBricks(ctx, arduinoApp, cfg, plat, cb); err != nil {
		return err
	}

	// Then the containers: a failure here is not worth waiting for a model to find out.
	cb(StreamMessage{data: "downloading the containers"})
	cb(StreamMessage{progress: &Progress{Name: "containers", Progress: 0.0}})
	if err := dockerhelper.PullImages(ctx, docker.Client(), dockerhelper.ComposeImages(prj),
		func(line string) { cb(StreamMessage{data: line}) },
		func(label string, curr, total int64) {
			// The containers are the first half of a prepare, the models the second.
			cb(StreamMessage{progress: &Progress{Name: label, Progress: float32(curr * 50 / total)}})
		}); err != nil {
		return withKind(ErrResourceDownload, fmt.Errorf("failed to download the containers of the release: %w", err))
	}

	// The release ships the records of its models: the index of this board is not the one
	// that built it and may not know them.
	models, err := releaseModels(&arduinoApp, docker, cfg, plat)
	if err != nil {
		return fmt.Errorf("cannot read the models the release ships: %w", err)
	}
	for i, model := range models.InternalModels {
		if model.NeedsNoDownload() {
			continue
		}
		// Each model gets an equal slice of the second half.
		span := 50.0 / float32(len(models.InternalModels))
		done := 50.0 + span*float32(i)
		cb(StreamMessage{data: "downloading the model " + model.ID})
		cb(StreamMessage{progress: &Progress{Name: "models", Progress: done}})
		if _, err := models.Install(ctx, docker, model.ID, plat, func(message modelsindex.StreamMessage) {
			if message.IsData() {
				cb(StreamMessage{data: message.GetData()})
			}
			if message.IsProgress() {
				p := message.GetProgress()
				cb(StreamMessage{progress: &Progress{
					Name:     model.ID,
					Progress: done + span*p.Progress/100,
					Current:  p.Current,
					Total:    p.Total,
				}})
			}
		}); err != nil {
			return withKind(ErrResourceDownload, fmt.Errorf("failed to download the model %q: %w", model.ID, err))
		}
	}

	cb(StreamMessage{progress: &Progress{Name: "", Progress: 100.0}})
	return nil
}

// prepareReleaseBricks installs the bricks from the bricks index the release is pinned to that
// are missing on the board. They are installed from the part of the bricks index the release
// froze, never from the one of the board, which may no longer list them or list other archives.
func prepareReleaseBricks(ctx context.Context, arduinoApp app.ArduinoApp, cfg config.Configuration, plat platform.Platform, cb func(StreamMessage)) error {
	bricksIndex, err := arduinoApp.ReleaseBricks(cfg.BricksDir())
	if err != nil {
		return fmt.Errorf("cannot read the bricks the release ships: %w", err)
	}
	missing := missingBricks(arduinoApp, bricksIndex.WithAppBricks(arduinoApp.LocalBricks))
	if len(missing) == 0 {
		return nil
	}
	frozenIndex, err := bricksindex.LoadFrozenBricksIndex(arduinoApp.ProvisioningStateDir())
	if err != nil {
		return fmt.Errorf("cannot read the bricks index the release froze: %w", err)
	}
	if err := installBricks(ctx, nil, cfg, nil, frozenIndex, plat, missing, false, cb); err != nil {
		return withKind(ErrResourceDownload, fmt.Errorf("failed to install the bricks of the release: %w", err))
	}
	return nil
}

// PrepareInstalledRelease renders the compose project of an already installed release
// and downloads what it needs to run, without starting it: the same rendering an
// install does, followed by the prepare part alone.
func PrepareInstalledRelease(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	arduinoApp app.ArduinoApp,
	cfg config.Configuration,
	plat platform.Platform,
	cb func(StreamMessage),
) error {
	if !arduinoApp.IsRelease() {
		return fmt.Errorf("%w: %q is not installed from a release", ErrBadRequest, arduinoApp.Name)
	}

	prj, err := renderRelease(ctx, docker, provisioner, arduinoApp, cfg, plat)
	if err != nil {
		return err
	}
	return PrepareRelease(ctx, docker, arduinoApp, prj, cfg, plat, cb)
}

// Given a list of docker images to check that they exist on the board, this function returns a reduced
// list, exluding all the images that are know to be present (because referenced by any of the containers
// on the board). This is a performance optimization.
func imagesToCheck(images []string, containers []container.Summary) []string {
	known := make(map[string]bool, len(containers))
	for _, c := range containers {
		known[c.Image] = true
	}
	return slices.DeleteFunc(slices.Clone(images), func(image string) bool { return known[image] })
}

// checkImages verifies the container images an app needs are on the board
func checkImages(
	ctx context.Context,
	docker command.Cli,
	prj *types.Project,
	containers []container.Summary,
) error {
	images := dockerhelper.ComposeImages(prj)
	for _, service := range prj.Services {
		// A built image is on the board once a start with a prepare built it.
		if service.Build != nil {
			images = append(images, api.GetImageNameOrDefault(service, prj.Name))
		}
	}
	for _, image := range imagesToCheck(images, containers) {
		present, err := dockerhelper.HasImage(ctx, docker.Client(), image)
		if err != nil {
			return err
		}
		if !present {
			return fmt.Errorf("%w: the container %q is not on the board", ErrNotPrepared, image)
		}
	}
	return nil
}

// prepareModels installs the models an editable app is wired with but does not have yet, so
// that a start downloads them in place instead of failing as not prepared. It resolves the
// models the same way checkBricks does, and leaves to it the reporting of anything wrong:
// an unknown or incompatible model is skipped here and fails the check that follows.
func prepareModels(
	ctx context.Context,
	docker command.Cli,
	bricks []app.Brick,
	index *bricksindex.BricksIndex,
	modelIndex *modelsindex.ModelsIndex,
	plat platform.Platform,
	cb func(StreamMessage),
) error {
	models := modelIndex.NewLookup()
	for _, appBrick := range bricks {
		indexBrick, found := index.FindBrick(appBrick.ID, appBrick.Version)
		if !found || !indexBrick.RequireModel {
			continue
		}
		selectedModel := cmp.Or(appBrick.Model, indexBrick.ModelName)
		model, err := models.ByID(ctx, selectedModel)
		if err != nil || model == nil || model.Status == modelsindex.InstalledStatus {
			// A model that is unknown, unreadable or already installed is not downloaded
			// here: checkBricks reports the first two, the last is nothing to do.
			continue
		}
		cb(StreamMessage{data: "downloading the model " + selectedModel})
		if _, err := modelIndex.Install(ctx, docker, selectedModel, plat, func(message modelsindex.StreamMessage) {
			if message.IsData() {
				cb(StreamMessage{data: message.GetData()})
			}
		}); err != nil {
			return fmt.Errorf("failed to download the model %q: %w", selectedModel, err)
		}
	}
	return nil
}

// renderRelease writes the compose file docker is given, from the templates the release
// froze. It runs once the release is in place: the paths it resolves are absolute.
func renderRelease(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	arduinoApp app.ArduinoApp,
	cfg config.Configuration,
	plat platform.Platform,
) (*types.Project, error) {
	bricksIndex, err := arduinoApp.ReleaseBricks(cfg.BricksDir())
	if err != nil {
		return nil, fmt.Errorf("cannot read the bricks the release ships: %w", err)
	}
	modelsIndex, err := releaseModels(&arduinoApp, docker, cfg, plat)
	if err != nil {
		return nil, fmt.Errorf("cannot read the models the release ships: %w", err)
	}

	// The secrets are empty until they are set on this board, which the render does not
	// need: an image name is frozen and no host fact depends on one.
	appEnv := appEnvironment(ctx, arduinoApp, bricksIndex, modelsIndex, plat)
	env := hostEnvironment(ctx, arduinoApp.FullPath, cfg).Merge(appEnv)
	prj, err := provisioner.Render(ctx, &arduinoApp, env, arduinoApp.Secrets(bricksIndex))
	if err != nil {
		return nil, fmt.Errorf("failed to render the compose file of the release: %w", err)
	}
	return prj, nil
}

// releaseModels is the models index a release ships in its .cache, the ones its build
// wired the app with.
func releaseModels(a *app.ArduinoApp, docker command.Cli, cfg config.Configuration, plat platform.Platform) (*modelsindex.ModelsIndex, error) {
	return modelsindex.Load(
		plat,
		a.ProvisioningStateDir(),
		cfg.ModelsDir(),
		cfg.CustomModelsDir(),
		docker.Client(),
		cfg,
	)
}

// appModels is the models index to validate the app against. A release validates against
// the models index its build froze, which knows its custom models.
func appModels(a *app.ArduinoApp, modelsIndex *modelsindex.ModelsIndex, docker command.Cli, cfg config.Configuration, plat platform.Platform) *modelsindex.ModelsIndex {
	if !a.IsRelease() {
		return modelsIndex
	}
	frozen, err := releaseModels(a, docker, cfg, plat)
	if err != nil {
		slog.Warn("cannot read the models the release ships", slog.String("app", a.Name), slog.String("error", err.Error()))
		return modelsIndex
	}
	return frozen
}
