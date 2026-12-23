// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// The servicelocator pkg should be used only under cmd/arduino-app-cli as a convenience to build our DI.

package servicelocator

import (
	"context"
	"sync"

	dockerCommand "github.com/docker/cli/cli/command"
	"go.bug.st/f"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

var globalConfig config.Configuration

func Init(cfg config.Configuration) {
	globalConfig = cfg
}

var (
	GetBricksLoader = sync.OnceValue(func() *bricksindex.Loader {
		return f.Must(bricksindex.NewLoader(GetPlatform(), globalConfig.AssetDir(), globalConfig.BricksDir()))
	})

	GetBricksIndex = func() *bricksindex.BricksIndex {
		return GetBricksLoader().Load()
	}

	GetModelsIndex = sync.OnceValue(func() *modelsindex.ModelsIndex {
		return f.Must(modelsindex.Load(GetPlatform(), globalConfig.AssetDir(), globalConfig.ModelsDir(), globalConfig.CustomModelsDir(), GetDockerClient().Client(), globalConfig))
	})

	GetRemoteBricksIndex = sync.OnceValue(func() *bricksindex.RemoteIndex {
		return bricksindex.NewRemoteIndex(globalConfig.BricksIndexDir())
	})

	GetServicesIndex = sync.OnceValue(func() *servicesindex.ServicesIndex {
		return f.Must(servicesindex.Load(GetPlatform(), globalConfig.AssetDir().Join("services")))
	})

	GetProvisioner = sync.OnceValue(func() *orchestrator.Provision {
		return f.Must(orchestrator.NewProvision(
			GetDockerClient(),
			globalConfig,
		))
	})

	docker *dockerCommand.DockerCli

	GetDockerClient = sync.OnceValue(func() *dockerCommand.DockerCli {
		docker = f.Must(dockerhelper.NewCli())
		return docker
	})

	CloseDockerClient = func() error {
		if docker != nil {
			return docker.Client().Close()
		}
		return nil
	}

	GetBrickService = sync.OnceValue(func() *bricks.Service {
		// The models come from the models index, which runs containers to read their status.
		return bricks.NewService(
			bricks.ModelLookup{
				CompatibleWithBrick: func(ctx context.Context, brickID string) ([]bricks.AIModel, error) {
					matches, err := GetModelsIndex().NewLookup().ByBrick(ctx, brickID)
					return f.Map(matches, func(m modelsindex.AIModelLite) bricks.AIModel {
						return bricks.AIModel{ID: m.ID, Name: m.Name, Description: m.Description}
					}), err
				},
				ModelForBrick: func(ctx context.Context, modelID, brickID string) (string, bool, error) {
					model, err := GetModelsIndex().NewLookup().ModelForBrick(ctx, modelID, brickID)
					if err != nil || model == nil {
						return "", false, err
					}
					return model.ID, true, nil
				},
			},
			GetBricksLoader(),
			GetRemoteBricksIndex(),
		)
	})

	GetAppIDProvider = sync.OnceValue(func() *appid.Provider {
		return appid.NewAppProvider(globalConfig, GetPlatform())
	})

	GetPlatform = sync.OnceValue(func() platform.Platform {
		return platform.GetPlatform(globalConfig.DataDir())
	})
)
