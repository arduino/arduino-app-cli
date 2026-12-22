// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"
	"reflect"

	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
)

// Hooks are what appbook cannot do on every platform: the work of docker on a board. Every hook is
// required, and Register panics on a nil one: NoHooks is the set with no docker.
type Hooks struct {
	// AppsStatus returns the status of every app by its path. An app missing from it never ran.
	AppsStatus func(ctx context.Context) (map[string]appbook.Status, error)
	// AppStatus returns the status of one app, for its details.
	AppStatus func(ctx context.Context, a app.ArduinoApp) appbook.Status
	// CheckAppNotRunning returns appbook.ErrAppRunning if the app runs: a running app cannot be renamed.
	CheckAppNotRunning func(ctx context.Context, a app.ArduinoApp) error
	// DestroyApp stops the app and removes what runs it, before its files are deleted.
	DestroyApp func(ctx context.Context, a app.ArduinoApp) error
	// PullBrickImages pulls the images of a downloaded brick before it is installed, and streams
	// the pull to onLine and onProgress.
	PullBrickImages func(ctx context.Context, b bricksindex.Brick, onLine func(string), onProgress func(label string, curr, total int64)) error
	// CheckBrickNotInUse returns bricksindex.ErrBrickInUse if a running app uses the brick.
	CheckBrickNotInUse func(ctx context.Context, id string, version *semver.Version) error
	// ReadBrickImages returns the images of the installed versions of a brick, by version, before
	// their files are deleted.
	ReadBrickImages func(ctx context.Context, id string, version *semver.Version, warn func(string)) (map[string][]string, error)
	// RemoveBrickImages removes the images of the uninstalled versions that nothing else uses.
	RemoveBrickImages func(ctx context.Context, imagesByVersion map[string][]string, uninstalled []string, warn func(string))
}

// NoHooks do nothing: the apps never ran, and no image is pulled or removed.
var NoHooks = Hooks{
	AppsStatus:         func(context.Context) (map[string]appbook.Status, error) { return map[string]appbook.Status{}, nil },
	AppStatus:          func(context.Context, app.ArduinoApp) appbook.Status { return appbook.StatusUninitialized },
	CheckAppNotRunning: func(context.Context, app.ArduinoApp) error { return nil },
	DestroyApp:         func(context.Context, app.ArduinoApp) error { return nil },
	PullBrickImages:    func(context.Context, bricksindex.Brick, func(string), func(string, int64, int64)) error { return nil },
	CheckBrickNotInUse: func(context.Context, string, *semver.Version) error { return nil },
	ReadBrickImages: func(context.Context, string, *semver.Version, func(string)) (map[string][]string, error) {
		return nil, nil
	},
	RemoveBrickImages: func(context.Context, map[string][]string, []string, func(string)) {},
}

// mustBeComplete panics on a nil hook.
func (h Hooks) mustBeComplete() {
	v := reflect.ValueOf(h)
	for i := range v.NumField() {
		if v.Field(i).IsNil() {
			panic("httpapi: the hook " + v.Type().Field(i).Name + " is nil")
		}
	}
}
