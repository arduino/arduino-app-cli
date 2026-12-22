// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/docker/cli/cli/command"
	"github.com/jub0bs/cors"
	"github.com/spf13/cobra"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/internal/api"
	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/appbook/httpapi"
	"github.com/arduino/arduino-app-cli/internal/buildtag"
	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/httprecover"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/pipewire"
	"github.com/arduino/arduino-app-cli/internal/releasebuild"
	"github.com/arduino/arduino-app-cli/internal/update"
	"github.com/arduino/arduino-app-cli/internal/update/apt"
	"github.com/arduino/arduino-app-cli/internal/update/arduino"
)

func NewDaemonCmd(cfg config.Configuration, version string) *cobra.Command {
	daemonCmd := &cobra.Command{
		Use:   "daemon",
		Short: "Run the Arduino App CLI as an HTTP daemon",
		Run: func(cmd *cobra.Command, args []string) {
			daemonPort, _ := cmd.Flags().GetString("port")

			err := stopArduinoContainers(cmd.Context(), servicelocator.GetDockerClient())
			if err != nil {
				slog.Warn("Failed to stop containers", slog.String("error", err.Error()))
			}

			app, err := orchestrator.GetDefaultApp(cfg)
			if err != nil {
				slog.Warn("failed to get default app", slog.String("error", err.Error()))
			}
			if app == nil {
				slog.Debug("app is not set")
				if err := pipewire.StopIfNotNeeded(cmd.Context(), cfg); err != nil {
					slog.Warn("Failed to reconcile leftover audio service linger", slog.String("error", err.Error()))
				}
			}

			// Download the bricks index in the background if not already downloaded.
			go func() {
				if cfg.BricksIndex == nil {
					return
				}
				_, err := bricksindex.LoadOrUpdateRemoteIndex(cmd.Context(), bricksindex.DownloadConfig("arduino-app-cli/"+version),
					cfg.BricksIndex, cfg.BricksIndexDir(), nil,
					func(msg string) { slog.Warn("bricks index not updated", slog.String("reason", msg)) })
				if err != nil {
					slog.Error("bricks index not available", slog.String("error", err.Error()))
				}
			}()

			// start the default app in the background
			go func() {
				slog.Info("Starting default app")
				err := orchestrator.StartDefaultApp(
					cmd.Context(),
					servicelocator.GetDockerClient(),
					servicelocator.GetProvisioner(),
					servicelocator.GetModelsIndex(),
					servicelocator.GetBricksIndex(),
					servicelocator.GetServicesIndex(),
					servicelocator.GetAppIDProvider(),
					cfg,
					servicelocator.GetPlatform(),
				)
				if err != nil {
					slog.Error("Failed to start default app", slog.String("error", err.Error()))
				} else {
					slog.Info("Default app started")
				}
			}()

			httpHandler(cmd.Context(), cfg, daemonPort, version)
		},
	}
	daemonCmd.Flags().String("port", "8080", "The TCP port the daemon will listen to")
	return daemonCmd
}

func httpHandler(ctx context.Context, cfg config.Configuration, daemonPort, version string) {
	slog.Info("Starting HTTP server", slog.String("address", ":"+daemonPort))

	corsConfig := cors.Config{
		Origins: []string{
			"wails://wails",
			"wails://wails.localhost:*",
			"http://wails.localhost:*",
			"http://localhost:*",
			"https://localhost:*",
		},
		Methods: []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodOptions,
			http.MethodDelete,
			http.MethodPatch,
		},
		RequestHeaders: []string{
			"Accept",
			"Authorization",
			"Content-Type",
			"X-API-Key",
		},
		MaxAgeInSeconds: 86400,
		ResponseHeaders: []string{},
	}

	appbookRoutes := func(mux *http.ServeMux) {
		httpapi.Register(mux,
			servicelocator.GetAppIDProvider(),
			servicelocator.GetBricksIndex(),
			servicelocator.GetBrickService(),
			cfg,
			servicelocator.GetPlatform(),
			bricksindex.DownloadConfig("arduino-app-cli/"+version),
			httpapi.Hooks{
				AppsStatus: func(ctx context.Context) (map[string]appbook.Status, error) {
					return orchestrator.AppsStatus(ctx, servicelocator.GetDockerClient())
				},
				AppStatus: func(ctx context.Context, a app.ArduinoApp) appbook.Status {
					return orchestrator.AppStatus(ctx, servicelocator.GetDockerClient(), a)
				},
				CheckAppNotRunning: func(ctx context.Context, a app.ArduinoApp) error {
					return orchestrator.CheckAppNotRunning(ctx, servicelocator.GetDockerClient(), a)
				},
				DestroyApp: func(ctx context.Context, a app.ArduinoApp) error {
					// The containers go at best effort: the files are deleted anyway.
					_ = orchestrator.StopAndDestroyApp(ctx, servicelocator.GetDockerClient(), servicelocator.GetPlatform(), a, cfg, nil)
					return nil
				},
				PullBrickImages: func(ctx context.Context, b bricksindex.Brick, onLine func(string), onProgress func(label string, curr, total int64)) error {
					return orchestrator.PullBrickImages(ctx, servicelocator.GetDockerClient(), servicelocator.GetServicesIndex(), b, onLine, onProgress)
				},
				CheckBrickNotInUse: func(ctx context.Context, id string, version *semver.Version) error {
					return orchestrator.CheckBrickNotInUse(ctx, servicelocator.GetDockerClient(), cfg, id, version)
				},
				ReadBrickImages: func(_ context.Context, id string, version *semver.Version, warn func(string)) (map[string][]string, error) {
					return orchestrator.ReadBrickImages(cfg, servicelocator.GetBricksIndex(), id, version, warn)
				},
				RemoveBrickImages: func(ctx context.Context, imagesByVersion map[string][]string, uninstalled []string, warn func(string)) {
					orchestrator.RemoveBrickImages(ctx, servicelocator.GetDockerClient(), cfg, servicelocator.GetBricksIndex(),
						servicelocator.GetServicesIndex(), servicelocator.GetModelsIndex(), imagesByVersion, uninstalled, warn)
				},
			},
		)
	}
	apiSrv := api.NewHTTPRouter(
		appbookRoutes,
		servicelocator.GetDockerClient(),
		version,
		func() *update.Manager {
			if buildtag.ImmutableOS {
				return nil
			}
			return update.NewManager(
				apt.New(),
				arduino.NewArduinoPlatformUpdater(servicelocator.GetPlatform(), cfg.ArduinoPlatformVersionConstraint),
			).WithSelfRestart()
		}(),
		servicelocator.GetProvisioner(),
		servicelocator.GetModelsIndex(),
		servicelocator.GetBricksIndex(),
		servicelocator.GetServicesIndex(),
		servicelocator.GetAppIDProvider(),
		servicelocator.GetPlatform(),
		cfg,
		releasebuild.NewEventBroker(),
		corsConfig.Origins,
	)

	// Wrap the API server with CORS middleware
	corsMiddlware, err := cors.NewMiddleware(corsConfig)
	if err != nil {
		panic(err)
	}
	apiSrv = corsMiddlware.Wrap(apiSrv)

	// Start the HTTP server
	address := "127.0.0.1:" + daemonPort
	// All the requests derive from srvCtx: canceling it interrupts all requests, including the long-lived
	// SSE streams, that otherwise block the shutdown until the timeout.
	srvCtx, cancelRequests := context.WithCancel(context.Background())
	httpSrv := http.Server{
		Addr:              address,
		Handler:           httprecover.RecoverPanic(apiSrv),
		ReadHeaderTimeout: 60 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return srvCtx },
	}
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			panic(err.Error())
		}
	}()

	<-ctx.Done()
	slog.Info("Shutting down HTTP server", slog.String("address", address))

	cancelRequests()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_ = httpSrv.Shutdown(shutdownCtx)
	cancel()
	slog.Info("HTTP server shut down", slog.String("address", address))
}

// stopArduinoContainers stops the Arduino containers that start running automatically when the board boots
func stopArduinoContainers(ctx context.Context, docker command.Cli) error {
	stopped, err := dockerhelper.StopContainers(ctx, docker.Client(), orchestrator.DockerAppLabel+"=true")
	slog.Debug("stopped the containers of the apps", slog.Int("containers", stopped))
	return err
}
