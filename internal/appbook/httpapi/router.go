// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// Package httpapi serves the app CRUD of appbook over HTTP.
package httpapi

import (
	"net/http"

	"go.bug.st/downloader/v3"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// NewRouter serves the app CRUD on a mux of its own.
func NewRouter(
	idProvider *appid.Provider,
	bricksLoader *bricksindex.Loader,
	brickService *bricks.Service,
	cfg config.Configuration,
	platform platform.Platform,
	downloadConfig downloader.Config,
	hooks Hooks,
) http.Handler {
	mux := http.NewServeMux()
	Register(mux, idProvider, bricksLoader, brickService, cfg, platform, downloadConfig, hooks)
	return mux
}

// Register adds the routes of the app CRUD to mux. A caller that serves other routes registers
// them on the same mux, so that a wrong method answers 405 on every route.
func Register(
	mux *http.ServeMux,
	idProvider *appid.Provider,
	bricksLoader *bricksindex.Loader,
	brickService *bricks.Service,
	cfg config.Configuration,
	platform platform.Platform,
	downloadConfig downloader.Config,
	hooks Hooks,
) {
	hooks.mustBeComplete()
	mux.Handle("GET /v1/config", HandleConfig(cfg))
	mux.Handle("GET /v1/examples", HandleExamples(cfg, bricksLoader, idProvider))
	mux.Handle("GET /v1/bricks", HandleBrickList(brickService, platform, cfg, downloadConfig))
	mux.Handle("GET /v1/bricks/{brickID}", HandleBrickDetails(brickService, idProvider, cfg, platform))
	mux.Handle("PUT /v1/bricks/{brickID}", HandleInstallBrick(cfg, bricksLoader, platform, downloadConfig, hooks.PullBrickImages))
	mux.Handle("DELETE /v1/bricks/{brickID}", HandleUninstallBrick(cfg, bricksLoader, hooks.CheckBrickNotInUse, hooks.RemoveBrickImages))

	mux.Handle("GET /v1/apps", HandleAppList(idProvider, bricksLoader, cfg, platform, hooks.AppsStatus))
	mux.Handle("POST /v1/apps", HandleAppCreate(bricksLoader, idProvider, cfg))
	mux.Handle("GET /v1/apps/{appID}", HandleAppDetails(bricksLoader, idProvider, cfg, hooks))
	mux.Handle("PATCH /v1/apps/{appID}", HandleAppDetailsEdits(bricksLoader, idProvider, cfg, hooks))
	mux.Handle("DELETE /v1/apps/{appID}", HandleAppDelete(idProvider, hooks.DestroyApp))
	mux.Handle("POST /v1/apps/{appID}/clone", HandleAppClone(idProvider, cfg))
	mux.Handle("GET /v1/apps/{appID}/export", HandleAppExport(idProvider, bricksLoader))
	mux.Handle("POST /v1/apps/import", HandleAppImport(cfg, idProvider))
	mux.Handle("GET /v1/apps/{appID}/bricks", HandleAppBrickInstancesList(brickService, idProvider))
	mux.Handle("GET /v1/apps/{appID}/bricks/{brickID}", HandleAppBrickInstanceDetails(brickService, idProvider))
	mux.Handle("PUT /v1/apps/{appID}/bricks/{brickID}", HandleBrickCreate(brickService, idProvider))
	mux.Handle("PATCH /v1/apps/{appID}/bricks/{brickID}", HandleBrickUpdates(brickService, idProvider))
	mux.Handle("DELETE /v1/apps/{appID}/bricks/{brickID}", HandleBrickDelete(brickService, idProvider))
	mux.Handle("POST /v1/apps/{appID}/bricks", HandleAppLocalBrickCreate(idProvider))
	mux.Handle("POST /v1/apps/{appID}/bricks/{brickID}/rename", HandleAppLocalBrickRename(brickService, idProvider))
}
