// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/fsnotify/fsnotify"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

const (
	createdAppRetryInterval = 200 * time.Millisecond
	createdAppTimeout       = 2 * time.Second
)

// WatchCreatedApps calls onCreated for each new app, also concurrently, until ctx is done or stop is called.
// stop waits for the running calls to return.
func WatchCreatedApps(ctx context.Context, cfg config.Configuration, idProvider *appid.Provider, onCreated func(AppInfo)) (stop func()) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		slog.Error("Unable to watch for created apps", slog.String("error", err.Error()))
		return func() {}
	}
	for _, dir := range []*paths.Path{cfg.AppsDir(), cfg.ReleasesDir()} {
		if err := watcher.Add(dir.String()); err != nil {
			slog.Error("Unable to watch for created apps", slog.String("path", dir.String()), slog.String("error", err.Error()))
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer watcher.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case err := <-watcher.Errors:
				slog.Error("Error watching for created apps", slog.String("error", err.Error()))
			case event := <-watcher.Events:
				path := paths.New(event.Name)
				if !event.Has(fsnotify.Create) || app.IsTmpAppDir(path) || !path.IsDir() {
					continue
				}
				wg.Go(func() {
					if info, ok := waitCreatedApp(ctx, cfg, idProvider, path); ok {
						onCreated(info)
					}
				})
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}

// waitCreatedApp retries because the files of an app are written after its folder.
func waitCreatedApp(ctx context.Context, cfg config.Configuration, idProvider *appid.Provider, path *paths.Path) (AppInfo, bool) {
	for range createdAppTimeout / createdAppRetryInterval {
		select {
		case <-ctx.Done():
			return AppInfo{}, false
		case <-time.After(createdAppRetryInterval):
		}

		created, err := app.Load(path)
		if err != nil {
			continue
		}
		info, err := newAppInfo(cfg, idProvider, created, StatusUninitialized)
		if err != nil {
			continue
		}
		release, isRelease := created.GetRelease()
		info.Release = isRelease
		info.ReleaseID = release.ID
		info.ReleaseLabel = release.ReleaseLabel
		info.CreatedAt = release.CreatedAt
		return info, true
	}
	return AppInfo{}, false
}
