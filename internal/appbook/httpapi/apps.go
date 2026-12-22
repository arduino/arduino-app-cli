// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"

	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
)

// Hooks run before the CRUD: they read and stop what runs the apps.
// A nil status map means the status is unknown.
type Hooks struct {
	AppsStatus func(ctx context.Context) (map[string]appbook.Status, error)
	// AppStatus is the status of one app in its details. Nil takes it from AppsStatus.
	AppStatus    func(ctx context.Context, a app.ArduinoApp) appbook.Status
	BeforeEdit   func(ctx context.Context, req appbook.AppEditRequest, a app.ArduinoApp) error
	BeforeDelete func(ctx context.Context, a app.ArduinoApp) error
	// PrepareBrick runs on a downloaded brick before it is installed. Nil only downloads it.
	PrepareBrick func(ctx context.Context, b bricksindex.Brick, onLine func(string), onProgress func(label string, curr, total int64)) error
	// UninstallBrick replaces the removal of the folders of a brick. Nil only removes them.
	UninstallBrick func(ctx context.Context, id string, version *semver.Version, warn func(string)) (bricksindex.UninstallResult, error)
}

// NoHooks do nothing: the apps have no status.
var NoHooks = Hooks{
	AppsStatus:   func(context.Context) (map[string]appbook.Status, error) { return nil, nil },
	BeforeEdit:   func(context.Context, appbook.AppEditRequest, app.ArduinoApp) error { return nil },
	BeforeDelete: func(context.Context, app.ArduinoApp) error { return nil },
}
