// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arduino/arduino-cli/commands"
	rpc "github.com/arduino/arduino-cli/rpc/cc/arduino/cli/commands/v1"
	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"
	"github.com/goccy/go-yaml"
	"github.com/gosimple/slug"
	"github.com/moby/moby/api/types/container"
	dockerClient "github.com/moby/moby/client"
	"github.com/sirupsen/logrus"
	"go.bug.st/f"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/helpers"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	appgenerator "github.com/arduino/arduino-app-cli/internal/orchestrator/app/generator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/launcher"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/pipewire"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

var (
	ErrAppAlreadyExists = fmt.Errorf("app already exists")
	ErrAppDoesntExists  = fmt.Errorf("app doesn't exist")
	ErrAppNotFound      = fmt.Errorf("app not found")
	ErrBadRequest       = fmt.Errorf("bad request")
	ErrNotPrepared      = fmt.Errorf("app is not prepared")
	ErrAppRunning       = fmt.Errorf("app is running")
)

type AppStreamMessage struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type MessageType string

const (
	UnknownType  MessageType = ""
	ProgressType MessageType = "progress"
	InfoType     MessageType = "info"
)

type StreamMessage struct {
	data     string
	progress *Progress
}

type Progress struct {
	Name     string
	Progress float32
	Current  int64
	Total    int64
}

func (p *StreamMessage) IsData() bool           { return p.data != "" }
func (p *StreamMessage) IsProgress() bool       { return p.progress != nil }
func (p *StreamMessage) GetData() string        { return p.data }
func (p *StreamMessage) GetProgress() *Progress { return p.progress }
func (p *StreamMessage) GetType() MessageType {
	if p.IsData() {
		return InfoType
	}
	if p.IsProgress() {
		return ProgressType
	}
	return UnknownType
}

func StartApp(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	modelsIndex *modelsindex.ModelsIndex,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	appToStart app.ArduinoApp,
	cfg config.Configuration,
	platform platform.Platform,
	verbose bool,
	prepare bool,
	cb func(StreamMessage),
) error {
	if cb == nil {
		cb = func(StreamMessage) {}
	}

	bricksIndex = appToStart.Bricks(bricksIndex)

	if err := ensureBricks(ctx, docker, cfg, servicesIndex, platform, appToStart, bricksIndex, prepare, cb); err != nil {
		return err
	}

	modelsIndex = appToStart.Models(modelsIndex, docker, cfg, platform)

	if prepare && !appToStart.IsRelease() {
		if err := prepareModels(ctx, docker, appToStart.Descriptor.Bricks, bricksIndex, modelsIndex, platform, cb); err != nil {
			return err
		}
	}

	if err := checkBricks(ctx, appToStart.Descriptor.Bricks, bricksIndex, modelsIndex, true); err != nil {
		return err
	}

	if err := checkPortCollisions(appToStart.Descriptor, bricksIndex, servicesIndex); err != nil {
		return err
	}

	if err := checkDevices(ctx, platform, bricksIndex, appToStart.Descriptor.Bricks); err != nil {
		return err
	}

	// The app containers give the status of each app and the images already on the board.
	appsStatus, appContainers, err := getAppsStatus(ctx, docker.Client())
	if err != nil {
		return fmt.Errorf("failed to list apps status: %w", err)
	}

	// Reject if another app is running/starting; otherwise stop any *other*
	// failed app so its sibling services release resources (ports, volumes)
	// that could conflict with the app we're starting.
	for _, s := range appsStatus {
		switch s.Status {
		case StatusRunning, StatusStarting:
			runningApp, err := app.Load(s.AppPath)
			if err != nil {
				return fmt.Errorf("failed to load running app: %w", err)
			}
			return fmt.Errorf("app %q is running", runningApp.Name)
		case StatusFailed:
			if s.AppPath.EqualsTo(appToStart.FullPath) {
				continue
			}
			failedApp, err := app.Load(s.AppPath)
			if err != nil {
				slog.Warn("skipping failed app: cannot load", slog.String("path", s.AppPath.String()), slog.String("error", err.Error()))
				continue
			}
			slog.Debug("stopping failed app before starting a new one", slog.String("name", failedApp.Name))
			if err := StopApp(ctx, docker, platform, failedApp, cfg, nil); err != nil {
				slog.Warn("failed to stop failed app", slog.String("name", failedApp.Name), slog.String("error", err.Error()))
			}
		}
	}

	cb(StreamMessage{data: fmt.Sprintf("Starting app %q", appToStart.Name)})

	// An app installed from a release holds in .cache what a start generates: the
	// compose files and the python env, frozen for the board it was built for.
	release, isRelease := appToStart.GetRelease()
	if isRelease {
		slog.Debug("starting an app installed from a release", slog.String("release", release.ID), slog.String("target", release.Target))
	}

	// We start PW for any platform or addon in order to be consistend with Network and SBC mode.
	if err := pipewire.EnsurePipewireRunning(ctx, cfg); err != nil {
		slog.Warn("failed to enable audio service linger", slog.String("error", err.Error()))
	}

	if err := setLedsToUserControlledMode(platform); err != nil {
		slog.Debug("unable to set status leds", slog.String("error", err.Error()))
	}

	cb(StreamMessage{progress: &Progress{Name: "preparing", Progress: 0.0}})

	if err := updateSketch(ctx, verbose, platform, appToStart, false, cb); err != nil {
		return err
	}

	if appToStart.MainPythonFile != nil {
		prj, err := provisionApp(ctx, docker, provisioner, modelsIndex, bricksIndex, servicesIndex, appToStart, cfg, platform, prepare, appContainers, cb)
		if err != nil {
			return err
		}

		slog.Debug("starting app", slog.String("project", prj.Name))
		line := func(line string) { cb(StreamMessage{data: line}) }
		err = dockerhelper.ComposeUp(ctx, docker, prj, line)
		if errors.Is(err, dockerhelper.ErrNetwork) {
			// The board is likely out of subnets: the apps give up the networks they
			// keep, and this app is started once more.
			cb(StreamMessage{data: "Could not create the network, freeing the ones the apps keep"})
			appContainers, pruneErr := dockerhelper.Containers(ctx, docker.Client(), DockerAppLabel+"=true")
			if pruneErr != nil {
				slog.Warn("failed to list the app containers", slog.String("error", pruneErr.Error()))
			}
			freed, pruneErr := dockerhelper.PruneNetworks(ctx, docker.Client(), ourNetworks(appContainers))
			if pruneErr != nil {
				slog.Warn("failed to free the networks of the apps", slog.String("error", pruneErr.Error()))
			}
			slog.Debug("freed app networks", slog.Int("count", freed))
			err = dockerhelper.ComposeUp(ctx, docker, prj, line)
		}
		if err != nil {
			return err
		}
	}
	cb(StreamMessage{progress: &Progress{Name: "", Progress: 100.0}})
	return nil
}

func stopAppWithCmd(ctx context.Context, docker command.Cli, platform platform.Platform, app app.ArduinoApp, cfg config.Configuration, cmd string, cb func(StreamMessage)) error {
	if cb == nil {
		cb = func(StreamMessage) {}
	}

	// Ignore cancellation requests, so that stopping an app is not interrupted in the middle.
	ctx = context.WithoutCancel(ctx)

	switch cmd {
	case "stop":
		cb(StreamMessage{data: fmt.Sprintf("Stopping app %q", app.Name)})
	case "down":
		cb(StreamMessage{data: fmt.Sprintf("Destroying  app %q", app.Name)})
	}

	if err := restoreLedsState(platform); err != nil {
		slog.Debug("unable to set status leds", slog.String("error", err.Error()))
	}

	if err := pipewire.StopIfNotNeeded(ctx, cfg); err != nil {
		slog.Debug("unable to disable audio service linger", slog.String("error", err.Error()))
	}

	if _, ok := app.GetSketchPath(); ok {
		// Before stopping the microcontroller we want to make sure that the app was running.
		running, err := getRunningApp(ctx, docker.Client())
		if err != nil {
			return err
		}
		if running != nil && running.FullPath.String() == app.FullPath.String() {
			cb(StreamMessage{data: "Stopping microcontroller..."})
			// Reset() triggers a reset of the microcontroller.
			// Note: If the sketch was compiled with 'Wait for App', the microcontroller
			// will stop and wait for the wait-for-app signal before restarting the sketch.
			// In all other boot modes (e.g., 'Wait for Linux' or 'Immediate'), the
			// sketch will simply restart.
			if err := platform.GetMicro().Reset(); err != nil {
				slog.Warn("failed to reset microcontroller", slog.String("error", err.Error()))
			}
		}
	}

	if app.MainPythonFile != nil {
		// The project name stops the app without its compose file, which an update
		// can remove, and finds what an older cli started just the same.
		projectName := composeProjectName(app.FullPath, cfg.AppsDir())
		prj := startedProject(ctx, &app, projectName)
		line := func(line string) { cb(StreamMessage{data: line}) }
		var err error
		switch cmd {
		case "down":
			err = dockerhelper.ComposeDown(ctx, docker, projectName, prj, line)
		default:
			err = dockerhelper.ComposeStop(ctx, docker, projectName, prj, line)
		}
		if err != nil {
			return err
		}
	}
	cb(StreamMessage{progress: &Progress{Name: "", Progress: 100.0}})
	return nil
}

func StopApp(ctx context.Context, dockerClient command.Cli, platform platform.Platform, app app.ArduinoApp, cfg config.Configuration, cb func(StreamMessage)) error {
	return stopAppWithCmd(ctx, dockerClient, platform, app, cfg, "stop", cb)
}

func StopAndDestroyApp(ctx context.Context, dockerClient command.Cli, platform platform.Platform, app app.ArduinoApp, cfg config.Configuration, cb func(StreamMessage)) error {
	if err := stopAppWithCmd(ctx, dockerClient, platform, app, cfg, "down", cb); err != nil {
		return err
	}
	if err := cleanAppCacheFiles(app, cb); err != nil {
		return err
	}
	if err := appRuntimeDir(cfg, app.FullPath).RemoveAll(); err != nil {
		slog.Warn("unable to remove the app runtime folder", slog.String("error", err.Error()))
	}
	return nil
}

func cleanAppCacheFiles(app app.ArduinoApp, cb func(StreamMessage)) error {
	if cb == nil {
		cb = func(StreamMessage) {}
	}

	// The .cache of an app installed from a release is what the release froze:
	// nothing regenerates it, so a destroy leaves it where it is.
	if app.IsRelease() {
		cb(StreamMessage{data: "Keeping the cache the release ships."})
		return nil
	}

	cachePath := app.FullPath.Join(".cache")

	if exists, _ := cachePath.ExistCheck(); !exists {
		cb(StreamMessage{data: "No cache to clean."})
		return nil
	}
	cb(StreamMessage{data: "Removing app cache files..."})
	slog.Debug("removing app cache", slog.String("path", cachePath.String()))
	if err := cachePath.RemoveAll(); err != nil {
		return fmt.Errorf("unable to remove app cache: %w", err)
	}
	cb(StreamMessage{data: "Cache removed successfully."})
	return nil
}

// RestartApp always restarts the user code of the app, the sketch included: in place for a running
// editable app, with a stop and a start for a running release or when force is set. An app that
// does not run is started.
func RestartApp(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	modelsIndex *modelsindex.ModelsIndex,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	appToStart app.ArduinoApp,
	cfg config.Configuration,
	platform platform.Platform,
	verbose bool,
	force bool,
	cb func(StreamMessage),
) error {
	if cb == nil {
		cb = func(StreamMessage) {}
	}

	runningApp, err := getRunningApp(ctx, docker.Client())
	if err != nil {
		return err
	}

	if runningApp != nil {
		if runningApp.FullPath.String() != appToStart.FullPath.String() {
			return fmt.Errorf("another app %q is running", runningApp.Name)
		}

		// The quicker reload operation is skipped if requested (force), or if the app is a release.
		// It is skipped also for an app with local brick containers: they mount the source of the brick, so its
		// changes do not change the compose project, and a reload of main would leave them running the old code.
		if !force && !appToStart.IsRelease() && !hasLocalBrickContainers(appToStart) {
			return restartInPlace(ctx, docker, provisioner, modelsIndex, bricksIndex, servicesIndex, appToStart, cfg, platform, verbose, cb)
		}

		if err := StopApp(ctx, docker, platform, *runningApp, cfg, cb); err != nil {
			return err
		}
	}

	return StartApp(ctx, docker, provisioner, modelsIndex, bricksIndex, servicesIndex, appToStart, cfg, platform, verbose, !appToStart.IsRelease(), cb)
}

func StartDefaultApp(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	modelsIndex *modelsindex.ModelsIndex,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	idProvider *appid.Provider,
	cfg config.Configuration,
	platform platform.Platform,
) error {
	app, err := GetDefaultApp(cfg)
	if err != nil {
		return fmt.Errorf("failed to get default app: %w", err)
	}
	if app == nil {
		// default app not set.
		return nil
	}

	status, err := AppDetails(ctx, docker, *app, bricksIndex, idProvider, cfg)
	if err != nil {
		return fmt.Errorf("failed to get app details: %w", err)
	}
	if status.Status == "running" {
		return nil
	}

	// TODO: we need to stop all other running app before starting the default app.
	if err := StartApp(ctx, docker, provisioner, modelsIndex, bricksIndex, servicesIndex, *app, cfg, platform, false, !app.IsRelease(), func(sm StreamMessage) {}); err != nil {
		return fmt.Errorf("failed to start app: %w", err)
	}

	return nil
}

type ListAppResult struct {
	Apps       []AppInfo       `json:"apps"`
	BrokenApps []BrokenAppInfo `json:"broken_apps"`
}

type AppInfo struct {
	ID          appid.ID `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Icon        string   `json:"icon"`
	Status      Status   `json:"status,omitempty"`
	Example     bool     `json:"example"`
	Default     bool     `json:"default"`
	// Release tells an app installed from a release, which is frozen, from an app,
	// which is edited. ReleaseID is the release it comes from.
	Release      bool       `json:"release"`
	ReleaseID    string     `json:"release_id,omitempty"`
	ReleaseLabel string     `json:"release_label,omitempty"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
}

type BrokenAppInfo struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

type ListAppRequest struct {
	ShowExamples    bool
	ShowOnlyDefault bool // List only the default app (runs at startup)
	ShowApps        bool
	ShowReleases    bool // List the apps installed from a release, which are read-only
	StatusFilter    Status
}

func ListApps(
	ctx context.Context,
	docker command.Cli,
	req ListAppRequest,
	idProvider *appid.Provider,
	bricksIndex *bricksindex.BricksIndex,
	cfg config.Configuration,
	platform platform.Platform,
) (ListAppResult, error) {
	// Get the default app to mark it in the list
	defaultApp, err := GetDefaultApp(cfg)
	if err != nil {
		slog.Warn("unable to get default app", slog.String("error", err.Error()))
	}

	// Get the status of all apps (it will return only the apps that have been started at least once)
	appsStatus, _, err := getAppsStatus(ctx, docker.Client())
	if err != nil {
		slog.Error("unable to get running app", slog.String("error", err.Error()))
	}

	// Retrieve all apps from the filesystem
	var pathsToExplore paths.PathList
	if req.ShowExamples || req.ShowOnlyDefault {
		pathsToExplore.AddAll(cfg.ExamplesDirs(platform))
		pathsToExplore.AddAll(cfg.ExamplesAdditionalDirs())
	}
	if req.ShowApps || req.ShowOnlyDefault {
		pathsToExplore.Add(cfg.AppsDir())
	}
	// The releases are apps, installed apart because they are read-only.
	if req.ShowReleases || req.ShowOnlyDefault {
		pathsToExplore.Add(cfg.ReleasesDir())
	}

	appPaths, err := app.FindAppsInFolders(pathsToExplore)
	if err != nil {
		slog.Error("unable to list apps", slog.String("error", err.Error()))
		return ListAppResult{}, err
	}

	// Go through all the known app paths, and create a result item for each.
	result := ListAppResult{Apps: []AppInfo{}, BrokenApps: []BrokenAppInfo{}}
	for _, file := range appPaths {
		app, err := app.Load(file)
		if err != nil {
			result.BrokenApps = append(result.BrokenApps, BrokenAppInfo{
				Name:  file.Base(),
				Error: fmt.Sprintf("unable to parse the app.yaml: %s", err.Error()),
			})
			continue
		}

		// Apply default-apps-only filter if requested
		isDefault := defaultApp != nil && defaultApp.FullPath.EqualsTo(app.FullPath)
		if req.ShowOnlyDefault && !isDefault {
			continue
		}

		// Retrieve the app status if available
		status := StatusUninitialized
		if idx := slices.IndexFunc(appsStatus, func(a AppStatusInfo) bool {
			return a.AppPath.EqualsTo(app.FullPath)
		}); idx != -1 {
			status = appsStatus[idx].Status
		}

		// Apply status filter if requested
		if req.StatusFilter != "" && req.StatusFilter != status {
			continue
		}

		// Get the app ID
		id, err := idProvider.IDFromPath(app.FullPath)
		if err != nil {
			return ListAppResult{}, fmt.Errorf("failed to get app ID from path %s: %w", file.String(), err)
		}

		// Filter example apps that use bricks incompatible with the board
		if bricksIndex != nil && id.IsExample() && !exampleCompatibleWithBricksIndex(app, bricksIndex) {
			continue
		}

		release, isRelease := app.GetRelease()

		result.Apps = append(result.Apps,
			AppInfo{
				ID:           id,
				Name:         app.Name,
				Description:  app.Descriptor.Description,
				Icon:         app.Descriptor.Icon,
				Status:       status,
				Example:      id.IsExample(),
				Default:      isDefault,
				Release:      isRelease,
				ReleaseID:    release.ID,
				ReleaseLabel: release.ReleaseLabel,
				CreatedAt:    release.CreatedAt,
			},
		)
	}

	return result, nil
}

// ListActiveApps returns all the apps that have a non-uninitialized status in Docker,
// i.e. all apps that have been started at least once, including apps located outside the
// standard apps directory and apps whose metadata is broken or missing on disk.
// The result is sorted by app path.
func ListActiveApps(
	ctx context.Context,
	docker command.Cli,
	idProvider *appid.Provider,
) ([]AppInfo, error) {
	// The statuses returned by getAppsStatus come only from Docker containers that have
	// been started, so StatusUninitialized is never present.
	appsStatus, _, err := getAppsStatus(ctx, docker.Client())
	if err != nil {
		return nil, fmt.Errorf("failed to list apps status: %w", err)
	}

	// getAppsStatus iterates over a map, so sort the result to have a deterministic output.
	slices.SortFunc(appsStatus, func(a, b AppStatusInfo) int {
		return strings.Compare(a.AppPath.String(), b.AppPath.String())
	})

	return f.Map(appsStatus, func(s AppStatusInfo) AppInfo {
		info := AppInfo{Status: s.Status}

		// The app directory can be removed while the app is running: compute the ID from
		// the path in the Docker labels without requiring it to exist on disk.
		if id, err := idProvider.IDFromPathAllowMissing(s.AppPath); err != nil {
			slog.Warn("unable to get app id", slog.String("path", s.AppPath.String()), slog.String("error", err.Error()))
		} else {
			info.ID = id
			info.Example = id.IsExample()
			info.Release = id.IsRelease()
		}

		userApp, err := app.Load(s.AppPath)
		if err != nil {
			slog.Warn("unable to load app metadata", slog.String("path", s.AppPath.String()), slog.String("error", err.Error()))
			info.Name = s.AppPath.Base()
			return info
		}

		info.Name = userApp.Name
		info.Description = userApp.Descriptor.Description
		info.Icon = userApp.Descriptor.Icon
		return info
	}), nil
}

// exampleCompatibleWithBricksIndex returns true if all built-in bricks referenced by the app
// are present in the given bricks index. Local bricks bundled with the app are always treated
// as compatible and are skipped in the check.
func exampleCompatibleWithBricksIndex(a app.ArduinoApp, idx *bricksindex.BricksIndex) bool {
	localBrickIDs := make(map[string]struct{}, len(a.LocalBricks))
	for _, lb := range a.LocalBricks {
		localBrickIDs[lb.ID] = struct{}{}
	}
	for _, brick := range a.Descriptor.Bricks {
		if _, isLocal := localBrickIDs[brick.ID]; isLocal {
			continue
		}
		if _, ok := idx.FindBrickByID(brick.ID); !ok {
			return false
		}
	}
	return true
}

type AppDetailedInfo struct {
	ID           appid.ID           `json:"id" required:"true" `
	Name         string             `json:"name" required:"true"`
	Path         string             `json:"path"`
	Description  string             `json:"description"`
	Icon         string             `json:"icon"`
	Status       Status             `json:"status" required:"true"`
	Example      bool               `json:"example"`
	Default      bool               `json:"default"`
	Release      bool               `json:"release"`
	ReleaseID    string             `json:"release_id,omitempty"`
	ReleaseLabel string             `json:"release_label,omitempty"`
	CreatedAt    *time.Time         `json:"created_at,omitempty"`
	Notes        string             `json:"notes,omitempty"`
	Bricks       []AppDetailedBrick `json:"bricks,omitempty"`
}

type AppDetailedBrick struct {
	ID           string             `json:"id" required:"true"`
	Name         string             `json:"name" required:"true"`
	Category     string             `json:"category,omitempty"`
	RequireModel bool               `json:"require_model"`
	Status       string             `json:"status" required:"true"`
	Source       bricksindex.Source `json:"source,omitempty"`
	Version      string             `json:"version,omitempty"`
}

func AppDetails(
	ctx context.Context,
	docker command.Cli,
	userApp app.ArduinoApp,
	bricksIndex *bricksindex.BricksIndex,
	idProvider *appid.Provider,
	cfg config.Configuration,
) (AppDetailedInfo, error) {
	bricksIndex = bricksIndex.WithAppBricks(userApp.LocalBricks)
	var wg sync.WaitGroup
	wg.Add(2)
	var defaultAppPath string
	var status Status
	go func() {
		defer wg.Done()
		app, err := getAppStatus(ctx, docker.Client(), userApp)
		if err != nil {
			slog.Warn("unable to get app status", slog.String("error", err.Error()), slog.String("path", userApp.FullPath.String()))
			status = StatusStopped
		} else {
			status = app.Status
		}
	}()
	go func() {
		defer wg.Done()
		defaultApp, err := GetDefaultApp(cfg)
		if err != nil {
			slog.Warn("unable to get default app", slog.String("error", err.Error()))
			return
		}
		if defaultApp == nil {
			return
		}
		defaultAppPath = defaultApp.FullPath.String()

	}()
	wg.Wait()

	id, err := idProvider.IDFromPath(userApp.FullPath)
	if err != nil {
		return AppDetailedInfo{}, err
	}

	release, isRelease := userApp.GetRelease()

	return AppDetailedInfo{
		ID:           id,
		Name:         userApp.Name,
		Path:         userApp.FullPath.String(),
		Description:  userApp.Descriptor.Description,
		Icon:         userApp.Descriptor.Icon,
		Status:       status,
		Example:      id.IsExample(),
		Default:      defaultAppPath == userApp.FullPath.String(),
		Release:      isRelease,
		ReleaseID:    release.ID,
		ReleaseLabel: release.ReleaseLabel,
		CreatedAt:    release.CreatedAt,
		Notes:        release.Notes,
		Bricks: f.Map(userApp.Descriptor.Bricks, func(b app.Brick) AppDetailedBrick {
			// FIXME: we should check if a brick is present in the remote index and return status:not_found
			bi, status := bricksIndex.FindAppBrick(b.ID, b.Version)
			// The id is the name of a brick that is not installed, so that the name is never empty.
			res := AppDetailedBrick{ID: b.ID, Name: b.ID, Status: string(status), Version: b.Version}
			if bi == nil {
				if status == bricksindex.AppBrickNotFound {
					slog.Warn("brick not found in bricks index", slog.String("id", b.ID), slog.String("app", userApp.FullPath.String()))
				}
				if status == bricksindex.AppBrickNotInstalled {
					res.Source = bricksindex.Index
				}
				return res
			}
			res.Name = bi.Name
			res.Source = bi.Source
			res.Category = bi.Category
			res.RequireModel = bi.RequireModel
			res.Version = bi.Version()
			return res
		}),
	}, nil
}

type CreateAppRequest struct {
	Name        string
	Icon        string
	Description string
	Bricks      []app.Brick
	SkipSketch  bool
}

type CreateAppResponse struct {
	ID appid.ID `json:"id"`
}

func CreateApp(
	req CreateAppRequest,
	bricksIndex *bricksindex.BricksIndex,
	idProvider *appid.Provider,
	cfg config.Configuration,
) (CreateAppResponse, error) {
	if req.Name == "" {
		return CreateAppResponse{}, fmt.Errorf("app name cannot be empty")
	}

	appBricks := make([]app.Brick, 0, len(req.Bricks))
	for _, brick := range req.Bricks {
		// A third-party brick that is not installed is not looked up: the start of the app installs it.
		if _, err := bricksIndex.CheckAppBrick(brick.ID, brick.Version); err != nil {
			return CreateAppResponse{}, fmt.Errorf("%w: %w", ErrBadRequest, err)
		}
		appBricks = append(appBricks, app.Brick{ID: brick.ID, Version: brick.Version})
	}

	basePath, appExists := findAppPathByName(req.Name, cfg)
	if appExists {
		existingID, err := idProvider.IDFromPath(basePath)
		if err != nil {
			return CreateAppResponse{}, ErrAppAlreadyExists
		}
		return CreateAppResponse{}, fmt.Errorf("%w with id: %q", ErrAppAlreadyExists, existingID)
	}
	appName := req.Name
	newApp := app.AppDescriptor{
		Name:        appName,
		Description: req.Description,
		Ports:       []int{},
		Bricks:      appBricks,
		Icon:        req.Icon,
	}
	if err := newApp.IsValid(); err != nil {
		return CreateAppResponse{}, fmt.Errorf("%w: %v", app.ErrInvalidApp, err)
	}

	if err := appgenerator.GenerateApp(basePath, newApp, req.SkipSketch); err != nil {
		return CreateAppResponse{}, fmt.Errorf("failed to create app: %w", err)
	}
	fatomic.Sync()
	id, err := idProvider.IDFromPath(basePath)
	if err != nil {
		return CreateAppResponse{}, fmt.Errorf("failed to get app id: %w", err)
	}
	return CreateAppResponse{ID: id}, nil
}

type CloneAppRequest struct {
	FromID appid.ID

	Name *string
	Icon *string
}

type CloneAppResponse struct {
	ID appid.ID `json:"id"`
}

func CloneApp(
	req CloneAppRequest,
	idProvider *appid.Provider,
	cfg config.Configuration,
) (response CloneAppResponse, cloneErr error) {
	originPath := req.FromID.ToPath()
	if !originPath.Exist() {
		return CloneAppResponse{}, ErrAppDoesntExists
	}
	if !originPath.Join("app.yaml").Exist() {
		return CloneAppResponse{}, app.ErrInvalidApp
	}

	var dstPath *paths.Path
	if req.Name != nil && *req.Name != "" {
		dstPath = cfg.AppsDir().Join(slug.Make(*req.Name))
		if dstPath.Exist() {
			return CloneAppResponse{}, ErrAppAlreadyExists
		}
	} else {
		for i := range 100 { // In case of name collision, we try up to 100 times.
			dstName := fmt.Sprintf("%s-copy%d", originPath.Base(), i)
			dstPath = cfg.AppsDir().Join(dstName)
			if !dstPath.Exist() {
				break
			}
		}
	}
	if err := dstPath.MkdirAll(); err != nil {
		return CloneAppResponse{}, fmt.Errorf("failed to create app directory: %w", err)
	}

	// In case something during the clone operation fails we remove the dst path
	defer func() {
		if cloneErr != nil {
			_ = dstPath.RemoveAll()
		}
	}()

	// The manifest stays behind: a copy of a release is an app, and is edited.
	list, err := originPath.ReadDir(paths.FilterOutNames(".cache", "data", app.ReleaseManifestFileName))
	if err != nil {
		return CloneAppResponse{}, fmt.Errorf("failed to read app directory: %w", err)
	}
	for _, file := range list {
		if file.IsDir() {
			if err := file.CopyDirTo(dstPath.Join(file.Base())); err != nil {
				return CloneAppResponse{}, fmt.Errorf("failed to copy directory: %w", err)
			}
		} else {
			if err := file.CopyTo(dstPath.Join(file.Base())); err != nil {
				return CloneAppResponse{}, fmt.Errorf("failed to copy file: %w", err)
			}
		}
	}

	if (req.Name != nil && *req.Name != "") || (req.Icon != nil && *req.Icon != "") {

		appYamlPath := dstPath.Join("app.yaml")
		if !appYamlPath.Exist() {
			return CloneAppResponse{}, fmt.Errorf("app.yaml not found in cloned app")
		}
		descriptor, err := app.ParseDescriptorFile(appYamlPath)
		if err != nil {
			return CloneAppResponse{}, fmt.Errorf("failed to parse app.yaml file: %w", err)
		}
		if req.Name != nil && *req.Name != "" {
			descriptor.Name = *req.Name
		}
		if req.Icon != nil && *req.Icon != "" {
			descriptor.Icon = *req.Icon
		}

		// TODO: implement MarshalYaml directly in the descriptor.
		newDescriptor, err := yaml.Marshal(descriptor)
		if err != nil {
			// TODO: should we consider this a fatal error, or we prefer to silently ignore the error?
			// Worst case, the optional fields will be the same as the source app.
			return CloneAppResponse{}, fmt.Errorf("failed to marshal app.yaml file: %w", err)
		}
		if err := appYamlPath.WriteFile(newDescriptor); err != nil {
			return CloneAppResponse{}, fmt.Errorf("failed to write app.yaml file: %w", err)
		}
	}
	fatomic.Sync()

	id, err := idProvider.IDFromPath(dstPath)
	if err != nil {
		return CloneAppResponse{}, fmt.Errorf("failed to get app id: %w", err)
	}
	return CloneAppResponse{ID: id}, nil
}

func DeleteApp(ctx context.Context, dockerClient command.Cli, platform platform.Platform, app app.ArduinoApp, cfg config.Configuration) error {
	// We try to remove docker related resources at best effort
	_ = StopAndDestroyApp(ctx, dockerClient, platform, app, cfg, func(StreamMessage) {})
	// TODO: Shall we report stop error?

	if err := app.FullPath.RemoveAll(); err != nil {
		return err
	}
	fatomic.Sync()
	return nil
}

const defaultAppFileName = "default.app"

func SetDefaultApp(app *app.ArduinoApp, cfg config.Configuration) error {
	defaultAppPath := cfg.DataDir().Join(defaultAppFileName)

	// Remove the default app file if the app is nil.
	if app == nil {
		err := defaultAppPath.Remove()
		if err != nil {
			slog.Warn("failed to remove default app file", slog.String("path", defaultAppPath.String()), slog.String("error", err.Error()))
			return nil
		}
		fatomic.Sync()
		return nil
	}

	return fatomic.WriteFile(defaultAppPath.String(), []byte(app.FullPath.String()), os.FileMode(0644))
}

func GetDefaultApp(cfg config.Configuration) (*app.ArduinoApp, error) {
	defaultAppFilePath := cfg.DataDir().Join(defaultAppFileName)
	if !defaultAppFilePath.Exist() {
		return nil, nil
	}

	defaultAppPath, err := defaultAppFilePath.ReadFile()
	if err != nil {
		return nil, err
	}
	defaultAppPath = bytes.TrimSpace(defaultAppPath)
	if len(defaultAppPath) == 0 {
		// If the file is empty, we remove it
		slog.Warn("default app file is empty", slog.String("path", string(defaultAppPath)))
		_ = defaultAppFilePath.Remove()
		return nil, nil
	}

	app, err := app.Load(paths.New(string(defaultAppPath)))
	if err != nil {
		// If the app is not valid, we remove the file
		slog.Warn("default app is not valid", slog.String("path", string(defaultAppPath)), slog.String("error", err.Error()))
		_ = defaultAppFilePath.Remove()
		return nil, err
	}

	return &app, nil
}

type AppEditRequest struct {
	Name        *string
	Icon        *string
	Description *string
	Default     *bool
}

func EditApp(
	ctx context.Context,
	docker command.Cli,
	req AppEditRequest,
	editApp *app.ArduinoApp,
	cfg config.Configuration,
) (editErr error) {
	if req.Name != nil && slug.Make(*req.Name) == "" {
		return fmt.Errorf("%w: invalid app name %q", app.ErrInvalidApp, *req.Name)
	}

	if req.Name != nil {
		// Containers keep the old app path in their labels: renaming a running app breaks them.
		status, err := getAppStatus(ctx, docker.Client(), *editApp)
		if err != nil {
			return fmt.Errorf("failed to get app status: %w", err)
		}
		if status.Status == StatusRunning || status.Status == StatusStarting || status.Status == StatusStopping {
			return ErrAppRunning
		}
	}

	if req.Name != nil || req.Icon != nil || req.Description != nil {
		if err := editAppFolder(req, editApp, cfg); err != nil {
			return err
		}
	}

	if req.Default != nil {
		if err := editAppDefaults(editApp, *req.Default, cfg); err != nil {
			return fmt.Errorf("failed to edit app defaults: %w", err)
		}
	}
	return nil
}

func editAppFolder(req AppEditRequest, editApp *app.ArduinoApp, cfg config.Configuration) error {
	editable, err := editApp.GetAsEditable()
	if err != nil {
		return err
	}

	if req.Name != nil {
		editable.Descriptor.Name = *req.Name
	}
	if req.Icon != nil {
		editable.Descriptor.Icon = *req.Icon
	}
	if req.Description != nil {
		editable.Descriptor.Description = *req.Description
	}

	if err := editable.Descriptor.IsValid(); err != nil {
		return fmt.Errorf("%w: %w", app.ErrInvalidApp, err)
	}

	if req.Name != nil {
		newPath, err := findRenamePath(editable.FullPath, slug.Make(*req.Name))
		if err != nil {
			return err
		}
		if !newPath.EqualsTo(editable.FullPath) {
			oldPath := editable.FullPath
			if err := editable.FullPath.Rename(newPath); err != nil {
				return fmt.Errorf("failed to rename app path: %w", err)
			}
			fatomic.Sync()
			editable.FullPath = newPath
			// The folder is already renamed: the edit must complete, so the client gets the new ID.
			if err := moveDefaultApp(oldPath, editApp, cfg); err != nil {
				slog.Warn("failed to update default app after renaming", slog.String("path", newPath.String()), slog.String("error", err.Error()))
			}
		}
		editable.Name = editable.Descriptor.Name
	}

	return editable.Save()
}

func findRenamePath(appPath *paths.Path, folderName string) (*paths.Path, error) {
	candidate := appPath.Parent().Join(folderName)
	for i := 1; i <= 100; i++ {
		if candidate.EqualsTo(appPath) || candidate.NotExist() {
			return candidate, nil
		}
		candidate = appPath.Parent().Join(fmt.Sprintf("%s-%d", folderName, i))
	}
	return nil, ErrAppAlreadyExists
}

func moveDefaultApp(oldPath *paths.Path, movedApp *app.ArduinoApp, cfg config.Configuration) error {
	defaultAppFilePath := cfg.DataDir().Join(defaultAppFileName)
	if defaultAppFilePath.NotExist() {
		return nil
	}
	defaultAppPath, err := defaultAppFilePath.ReadFile()
	if err != nil {
		return err
	}
	if string(bytes.TrimSpace(defaultAppPath)) != oldPath.String() {
		return nil
	}
	return SetDefaultApp(movedApp, cfg)
}

func editAppDefaults(userApp *app.ArduinoApp, isDefault bool, cfg config.Configuration) error {
	if isDefault {
		if err := SetDefaultApp(userApp, cfg); err != nil {
			return fmt.Errorf("failed to set default app: %w", err)
		}
		return nil
	}

	defaultApp, err := GetDefaultApp(cfg)
	if err != nil {
		return fmt.Errorf("failed to get default app: %w", err)
	}

	// No default app set, nothing to unset.
	if defaultApp == nil {
		return nil
	}

	// Unset only if the current default is the same as the app being edited.
	if defaultApp.FullPath.String() == userApp.FullPath.String() {
		if err := SetDefaultApp(nil, cfg); err != nil {
			return fmt.Errorf("failed to unset default app: %w", err)
		}
	}
	return nil
}

// restartInPlace restarts the app in place with a docker compose up, and compiles and restarts the sketch.
// When only the Python code changed, the launcher reloads it.
func restartInPlace(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	modelsIndex *modelsindex.ModelsIndex,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	appToStart app.ArduinoApp,
	cfg config.Configuration,
	platform platform.Platform,
	verbose bool,
	cb func(StreamMessage),
) error {
	bricksIndex = appToStart.Bricks(bricksIndex)
	if err := ensureBricks(ctx, docker, cfg, servicesIndex, platform, appToStart, bricksIndex, true, cb); err != nil {
		return err
	}
	modelsIndex = appToStart.Models(modelsIndex, docker, cfg, platform)
	if err := prepareModels(ctx, docker, appToStart.Descriptor.Bricks, bricksIndex, modelsIndex, platform, cb); err != nil {
		return err
	}
	if err := checkBricks(ctx, appToStart.Descriptor.Bricks, bricksIndex, modelsIndex, true); err != nil {
		return err
	}
	if err := checkPortCollisions(appToStart.Descriptor, bricksIndex, servicesIndex); err != nil {
		return err
	}
	if err := checkDevices(ctx, platform, bricksIndex, appToStart.Descriptor.Bricks); err != nil {
		return err
	}

	cb(StreamMessage{data: fmt.Sprintf("Restarting app %q", appToStart.Name)})
	cb(StreamMessage{progress: &Progress{Name: "preparing", Progress: 0.0}})

	if err := updateSketch(ctx, verbose, platform, appToStart, true, cb); err != nil {
		return err
	}

	if appToStart.MainPythonFile != nil {
		// The images of the app containers are known to be on the board.
		appContainers, err := dockerhelper.Containers(ctx, docker.Client(), DockerAppLabel+"=true")
		if err != nil {
			return err
		}
		prj, err := provisionApp(ctx, docker, provisioner, modelsIndex, bricksIndex, servicesIndex, appToStart, cfg, platform, true, appContainers, cb)
		if err != nil {
			return err
		}
		kept, err := mainContainer(ctx, docker.Client(), appToStart.FullPath)
		if err != nil {
			return err
		}
		upToDate, err := dockerhelper.ComposeUpToDate(ctx, docker.Client(), prj)
		if err != nil {
			return err
		}
		if upToDate {
			cb(StreamMessage{data: "The containers of the app are up to date"})
		} else if err := dockerhelper.ComposeUp(ctx, docker, prj, func(line string) { cb(StreamMessage{data: line}) }); err != nil {
			return err
		}
		after, err := mainContainer(ctx, docker.Client(), appToStart.FullPath)
		if err != nil {
			return err
		}
		// A main container compose kept running gets the new app from the launcher, a new one starts it
		if kept != nil && kept.State == container.StateRunning && after != nil && after.ID == kept.ID {
			socket := appRuntimeDir(cfg, appToStart.FullPath).Join(launcherSocketFile)
			// Only the first process of the container answers as the launcher
			_, err = launcher.New(socket.String(), 15*time.Second).WithPeer(func(pid int) error {
				inspected, err := docker.Client().ContainerInspect(ctx, after.ID, dockerClient.ContainerInspectOptions{})
				if err != nil {
					return err
				}
				if state := inspected.Container.State; state == nil || state.Pid != pid {
					return fmt.Errorf("pid %d is not the first process of the app container", pid)
				}
				return nil
			}).Start(ctx, nil)
			// A container without a listening launcher, or with a stale one, needs to start again
			var refused *launcher.Error
			switch {
			case err == nil:
				cb(StreamMessage{data: "Reloading the app in its container"})
			case errors.Is(err, launcher.ErrNotListening):
				cb(StreamMessage{data: "No app launcher listens in the container, restarting the container"})
				_, err = docker.Client().ContainerRestart(ctx, after.ID, dockerClient.ContainerRestartOptions{})
			case errors.As(err, &refused) && refused.Code == launcher.CodeStale:
				cb(StreamMessage{data: "The dependencies of the app changed, restarting the container"})
				_, err = docker.Client().ContainerRestart(ctx, after.ID, dockerClient.ContainerRestartOptions{})
			}
			if err != nil {
				return err
			}
		}
	}
	cb(StreamMessage{progress: &Progress{Name: "", Progress: 100.0}})
	return nil
}

// updateSketch puts the sketch of the app on the micro: a release uploads the firmware it
// ships, an editable app is compiled first.
func updateSketch(ctx context.Context, verbose bool, platform platform.Platform, appToStart app.ArduinoApp, skipUnchanged bool, cb func(StreamMessage)) error {
	if _, ok := appToStart.GetSketchPath(); !ok {
		return nil
	}

	sketchCallbackWriter := NewCallbackWriter(func(line string) {
		cb(StreamMessage{data: line})
	})

	if appToStart.IsRelease() {
		cb(StreamMessage{progress: &Progress{Name: "uploading sketch", Progress: 0.0}})

		// The firmware of a release is the one the build compiled: a start only uploads it.
		fwFile := appToStart.ProvisioningStateDir().Join(ReleaseFirmwareFileName)
		if err := uploadFirmwareFile(ctx, verbose, fwFile, sketchCallbackWriter); err != nil {
			return err
		}
	} else {
		cb(StreamMessage{progress: &Progress{Name: "sketch compiling and uploading", Progress: 0.0}})

		if editable, err := appToStart.GetAsEditable(); err == nil {
			if ok, err := migrateRemoveRouterBridgeIfNeeded(ctx, platform, editable); err != nil {
				cb(StreamMessage{data: "Failed to apply app migration for platform arduino:zephyr >0.54.1. Error: " + err.Error()})
			} else if ok {
				cb(StreamMessage{data: "Applied app migration for platform arduino:zephyr >0.54.1. Arduino_RouterBridge is now part of the platform and shouldn't be explicitly specified"})
			}
		}

		if err := compileUploadSketch(ctx, verbose, platform, appToStart, skipUnchanged, sketchCallbackWriter); err != nil {
			return err
		}
	}

	cb(StreamMessage{progress: &Progress{Name: "sketch updated", Progress: 10.0}})
	return nil
}

// provisionApp writes and renders the compose files of the app, and fetches its images
// when prepare is set. The images of the containers are known to be on the board.
func provisionApp(
	ctx context.Context,
	docker command.Cli,
	provisioner *Provision,
	modelsIndex *modelsindex.ModelsIndex,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	appToStart app.ArduinoApp,
	cfg config.Configuration,
	platform platform.Platform,
	prepare bool,
	containers []container.Summary,
	cb func(StreamMessage),
) (*types.Project, error) {
	appEnv := appEnvironment(ctx, appToStart, bricksIndex, modelsIndex, platform)

	cb(StreamMessage{data: "python provisioning"})
	provisionStartProgress := float32(0.0)
	if _, ok := appToStart.GetSketchPath(); ok {
		provisionStartProgress = 10.0
	}

	cb(StreamMessage{progress: &Progress{Name: "python provisioning", Progress: provisionStartProgress}})

	// The compose files of a release are the ones the build resolved for the
	// target board: resolving them again here would replace them.
	if !appToStart.IsRelease() {
		// An app is provisioned every time it is started: it is editable, so its
		// bricks, model or ports may have changed since the last run.
		if err := provisioner.Resolve(&appToStart, appToStart.ProvisioningStateDir(), bricksIndex, servicesIndex, cfg, appEnv, platform); err != nil {
			return nil, err
		}
	}

	// What the template references, answered on this board. The app half is in
	// the template already, frozen, when the app comes from a release.
	env := hostEnvironment(ctx, appToStart.FullPath, cfg).Merge(appEnv)
	prj, err := provisioner.Render(ctx, &appToStart, env, appToStart.Secrets(bricksIndex))
	if err != nil {
		return nil, err
	}

	// Without a prepare, a start never fetches nor builds an image: it fails on a
	// missing one and asks for a prepare first.
	if !prepare {
		if err := checkImages(ctx, docker, prj, containers); err != nil {
			return nil, err
		}
		for name, service := range prj.Services {
			service.PullPolicy = types.PullPolicyNever
			prj.Services[name] = service
		}
	}

	// The folder the launcher binds its socket in, created by the daemon so that the
	// app user owns it: docker would create a missing bind source as root.
	if launcherServed(prj) {
		if err := appRuntimeDir(cfg, appToStart.FullPath).MkdirAll(); err != nil {
			return nil, fmt.Errorf("failed to create the app runtime folder: %w", err)
		}
	}

	cb(StreamMessage{data: "python downloading"})

	if err := dockerhelper.PullImages(ctx, docker.Client(), imagesToCheck(dockerhelper.ComposeImages(prj), containers),
		func(line string) { cb(StreamMessage{data: line}) },
		func(label string, curr, total int64) {
			// Downloading the images is from 20% to 80% of the start of an app.
			cb(StreamMessage{progress: &Progress{Name: label, Progress: 20 + float32(curr*60/total)}})
		}); err != nil {
		return nil, err
	}
	return prj, nil
}

func compileUploadSketch(
	ctx context.Context,
	verbose bool,
	platform platform.Platform,
	arduinoApp app.ArduinoApp,
	skipUnchanged bool,
	w io.Writer,
) error {
	sketchPath, ok := arduinoApp.GetSketchPath()
	if !ok {
		return fmt.Errorf("no sketch path found in the Arduino app")
	}
	// Make the cache dir for the compiled sketch
	buildPath := arduinoApp.SketchBuildPath()
	if err := buildPath.MkdirAll(); err != nil {
		return fmt.Errorf("failed to create build directory: %w", err)
	}

	if skipUnchanged {
		if uploaded, err := uploadUnchangedSketch(ctx, platform, sketchPath, buildPath, w); err != nil || uploaded {
			return err
		}
	}
	// Getting here means a build is needed. Delete any existing, stale, fingerprint file.
	if err := removeSketchFingerprint(buildPath); err != nil {
		return fmt.Errorf("failed to remove the sketch fingerprint: %w", err)
	}

	srv, inst, err := initializeArduinoCli(ctx, sketchPath, w)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = srv.Destroy(ctx, &rpc.DestroyRequest{Instance: inst})
	}()

	boardInfo, err := getBoardDetails(ctx, platform)
	if err != nil {
		slog.Warn("failed to get board details", slog.String("error", err.Error()))
	}
	fqbn, useLegacyFlashToRam := sketchFQBN(platform, boardMenuOptions(boardInfo))

	// The fingerprint of the inputs, computed before the build reads them.
	var hash string
	if boardInfo != nil {
		hash = sketchBuildFingerprint(ctx, srv, sketchPath, fqbn, useLegacyFlashToRam, boardInfo.GetVersion())
	}

	// Compile the sketch
	if err := compileSketch(
		ctx, srv, inst,
		sketchPath, buildPath,
		platform, fqbn,
		verbose, w,
	); err != nil {
		return err
	}
	if hash != "" {
		// Every build records its fingerprint, so that a later restart can skip the build
		// when the sketch did not change.
		if err := saveSketchFingerprint(buildPath, sketchPath, hash); err != nil {
			slog.Warn("failed to save the sketch fingerprint", slog.String("error", err.Error()))
		}
	}

	// Upload the sketch
	if err := uploadSketch(
		ctx, srv, inst,
		sketchPath, buildPath,
		useLegacyFlashToRam,
		fqbn, w,
	); err != nil {
		return err
	}

	return nil
}

func uploadFirmwareFile(
	ctx context.Context,
	verbose bool,
	fwFile *paths.Path,
	w io.Writer,
) error {
	srv, inst, err := initializeArduinoCli(ctx, nil, w)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = srv.Destroy(ctx, &rpc.DestroyRequest{Instance: inst})
	}()

	// Upload the sketch
	uploadServ, _ := commands.UploadFirmwareFileToServerStreams(ctx, w, w)
	if err := srv.UploadFirmwareFile(&rpc.UploadFirmwareFileRequest{
		Instance:     inst,
		FirmwareFile: fwFile.String(),
		Verbose:      verbose,
	}, uploadServ); err != nil {
		return err
	}
	return nil
}

func initializeArduinoCli(ctx context.Context, sketchPath *paths.Path, w io.Writer) (_ rpc.ArduinoCoreServiceServer, _ *rpc.Instance, _err error) {
	logrus.SetLevel(logrus.ErrorLevel) // Reduce the log level of arduino-cli
	srv := commands.NewArduinoCoreServer()
	if err := SetArduinoCliConfig(ctx, srv); err != nil {
		return nil, nil, err
	}

	var inst *rpc.Instance
	if resp, err := srv.Create(ctx, &rpc.CreateRequest{}); err != nil {
		return nil, nil, err
	} else {
		inst = resp.GetInstance()
	}
	defer func() {
		if _err != nil {
			_, _ = srv.Destroy(ctx, &rpc.DestroyRequest{Instance: inst})
		}
	}()

	initReq := &rpc.InitRequest{
		Instance: inst,
	}
	if sketchPath != nil {
		sketchResp, err := srv.LoadSketch(ctx, &rpc.LoadSketchRequest{SketchPath: sketchPath.String()})
		if err != nil {
			return nil, nil, err
		}
		sketch := sketchResp.GetSketch()
		profile := sketch.GetDefaultProfile().GetName()
		if profile == "" {
			return nil, nil, fmt.Errorf("sketch %q has no default profile", sketchPath)
		}

		initReq.Profile = profile
		initReq.SketchPath = sketchPath.String()
	}

	if err := srv.Init(
		initReq,
		commands.InitStreamResponseToCallbackFunction(ctx, func(r *rpc.InitResponse) error {
			var response string
			switch msg := r.GetMessage().(type) {
			case *rpc.InitResponse_InitProgress:
				if progress := msg.InitProgress.GetTaskProgress(); progress != nil {
					response = helpers.ArduinoCLITaskProgressToString(progress)
				}
				if progress := msg.InitProgress.GetDownloadProgress(); progress != nil {
					response = helpers.ArduinoCLIDownloadProgressToString(progress)
				}
			case *rpc.InitResponse_Error:
				response = "Error: " + msg.Error.String()
			case *rpc.InitResponse_Profile:
				response = fmt.Sprintf(
					"Sketch profile configured: Name=%q, Port=%q",
					msg.Profile.GetName(),
					msg.Profile.GetPort(),
				)
			}
			if _, err := w.Write([]byte(response + "\n")); err != nil {
				return err
			}

			return nil
		}),
	); err != nil {
		return nil, nil, err
	}
	return srv, inst, nil
}

func compileSketch(
	ctx context.Context,
	srv rpc.ArduinoCoreServiceServer,
	inst *rpc.Instance,
	sketchPath, buildPath *paths.Path,
	platform platform.Platform,
	fqbn string,
	verbose bool,
	w io.Writer,
) error {
	// build the sketch
	slog.Debug("compile sketch", slog.String("fqbn", fqbn))

	server, getCompileResult := commands.CompilerServerToStreams(ctx, w, w, nil)
	compileReq := rpc.CompileRequest{
		Instance:   inst,
		Fqbn:       fqbn,
		SketchPath: sketchPath.String(),
		BuildPath:  buildPath.String(),
		Jobs:       platform.CompileJobs,
		Verbose:    verbose,
	}
	if err := srv.Compile(&compileReq, server); err != nil {
		return err
	}

	// Output compilations details
	result := getCompileResult()
	f.Assert(result != nil, "Failed to get compilation result")
	// TODO: maybe handle result.GetDiagnostics()
	boardPlatform := result.GetBoardPlatform()
	if boardPlatform != nil {
		_, _ = w.Write([]byte("Board platform: " + boardPlatform.GetId() + " (" + boardPlatform.GetVersion() + ") in " + boardPlatform.GetInstallDir() + "\n"))
	}
	buildPlatform := result.GetBuildPlatform()
	if buildPlatform != nil && buildPlatform.GetInstallDir() != boardPlatform.GetInstallDir() {
		_, _ = w.Write([]byte("Build platform: " + buildPlatform.GetId() + " (" + buildPlatform.GetVersion() + ") in " + buildPlatform.GetInstallDir() + "\n"))

	}
	for _, lib := range result.GetUsedLibraries() {
		_, _ = w.Write([]byte("Used library " + lib.GetName() + " (" + lib.GetVersion() + ") in " + lib.GetInstallDir() + "\n"))
	}
	return nil
}

// uploadSketch flashes what buildPath holds, whether a compile has just written it or
// a release ships it.
func uploadSketch(
	ctx context.Context,
	srv rpc.ArduinoCoreServiceServer,
	inst *rpc.Instance,
	sketchPath, buildPath *paths.Path,
	useLegacyFlashToRam bool,
	fqbn string,
	w io.Writer,
) error {
	// Support the legacy ram upload option if there isn't the new wait_linux_boot option.
	if useLegacyFlashToRam {
		if err := legacyUploadSketchInRam(ctx, w, srv, inst, fqbn, sketchPath.String(), buildPath.String()); err != nil {
			slog.Warn("failed to upload in ram mode, trying to configure the board in ram mode, and retry", slog.String("error", err.Error()))
			if err := configureMicroInRamMode(ctx, w, srv, inst, fqbn); err != nil {
				return err
			}
			return legacyUploadSketchInRam(ctx, w, srv, inst, fqbn, sketchPath.String(), buildPath.String())
		}
		return nil
	}

	stream, _ := commands.UploadToServerStreams(ctx, w, w)
	return srv.Upload(&rpc.UploadRequest{
		Instance:   inst,
		Fqbn:       fqbn,
		SketchPath: sketchPath.String(),
		ImportDir:  buildPath.String(),
	}, stream)
}

// migrateRemoveRouterBridgeIfNeeded removes the Arduino_RouterBridge library from the sketch profile to allow automatic update of the library.
// This is needed by the platform 0.55 will need a new Arduino_RouterBridge library to allow Serial output redirection to Monitor.
// The migration is applied only if the platform in the profile doesn't specify a version.
func migrateRemoveRouterBridgeIfNeeded(ctx context.Context, platform platform.Platform, app app.Editable) (bool, error) {
	logrus.SetLevel(logrus.ErrorLevel) // Reduce the log level of arduino-cli
	srv := commands.NewArduinoCoreServer()
	if err := SetArduinoCliConfig(ctx, srv); err != nil {
		return false, err
	}

	var inst *rpc.Instance
	if resp, err := srv.Create(ctx, &rpc.CreateRequest{}); err != nil {
		return false, err
	} else {
		inst = resp.GetInstance()
	}
	defer func() {
		_, _ = srv.Destroy(ctx, &rpc.DestroyRequest{Instance: inst})
	}()

	sketchPath, ok := app.GetSketchPath()
	if !ok {
		return false, fmt.Errorf("no sketch path found in the Arduino app")
	}
	sketchResp, err := srv.LoadSketch(ctx, &rpc.LoadSketchRequest{SketchPath: sketchPath.String()})
	if err != nil {
		return false, err
	}

	sketch := sketchResp.GetSketch()
	platforms := sketch.GetDefaultProfile().GetPlatforms()
	if slices.ContainsFunc(platforms, func(p *rpc.ProfilePlatformReference) bool {
		return p.GetId() == platform.PlatformID && p.GetVersion() != ""
	}) {
		slog.Debug("skip migration if the platform in the profiles specifies a version")
		return false, nil
	}

	if err := srv.Init(
		&rpc.InitRequest{Instance: inst},
		commands.InitStreamResponseToCallbackFunction(ctx, func(r *rpc.InitResponse) error {
			return nil
		}),
	); err != nil {
		return false, err
	}

	boardInfo, err := srv.BoardDetails(ctx, &rpc.BoardDetailsRequest{
		Instance: inst,
		Fqbn:     platform.FQBN,
	})
	if err != nil {
		return false, err
	}

	platformVersion, err := semver.Parse(boardInfo.GetVersion())
	if err != nil {
		return false, fmt.Errorf("unable to get installed platform version: %w", err)
	}
	slog.Debug("Installed platform version", "version", platformVersion.String())

	if platformVersion.GreaterThan(semver.MustParse("0.54.1")) {
		libs, err := ListSketchLibraries(ctx, *app.App())
		if err != nil {
			return false, fmt.Errorf("unable to list sketch libraries: %w", err)
		}
		if slices.ContainsFunc(libs, func(lib LibraryReleaseID) bool {
			return lib.Name == "Arduino_RouterBridge"
		}) {
			if _, err := RemoveSketchLibrary(ctx, app, LibraryReleaseID{
				Name: "Arduino_RouterBridge",
			}, true); err != nil {
				return false, err
			}
			return true, nil
		} else {
			return false, nil
		}
	}

	return false, nil
}

type ConfigResponse struct {
	Directories  ConfigDirectories `json:"directories"`
	PythonRunner string            `json:"python_runner"`
	// PythonRunnerResolved is the Python runner image after DOCKER_REGISTRY_BASE and DOCKER_PYTHON_BASE_IMAGE overrides.
	PythonRunnerResolved string `json:"python_runner_resolved"`
}

type ConfigDirectories struct {
	Data     string `json:"data"`
	Apps     string `json:"apps"`
	Examples string `json:"examples"`
}

func GetOrchestratorConfig(cfg config.Configuration) ConfigResponse {
	return ConfigResponse{
		Directories: ConfigDirectories{
			Data: cfg.DataDir().String(),
			Apps: cfg.AppsDir().String(),
			// FIXME: ExamplesDir() is not the right directory, we should return the examples by board directory.
			// Examples: cfg.ExamplesDir().String(),
		},
		PythonRunner:         cfg.RunnerVersion,
		PythonRunnerResolved: cfg.PythonImage,
	}
}
