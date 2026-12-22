// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// Package appbook serves the app CRUD over HTTP, on the directories the caller chooses.
package appbook

import (
	"fmt"
	"net/http"

	"github.com/arduino/go-paths-helper"

	"github.com/arduino/arduino-app-cli/internal/appbook/httpapi"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

type Config struct {
	// AppsDir holds the apps the user edits. AppsDir and DataDir are separate folders, and
	// neither path starts the other: apps and data, not apps and apps-data.
	AppsDir string
	// DataDir holds the examples, the installed releases, the default app and, in assets/<Version>, the bricks catalog.
	DataDir string
	// Version is the version of the python runner whose bricks catalog is served, as on a board.
	Version string
}

// New serves the app CRUD on the directories of cfg.
// DataDir must hold assets/<Version>/bricks-list.yaml. Relative directories are made absolute.
func New(cfg Config) (http.Handler, error) {
	appsDir, err := absDir("AppsDir", cfg.AppsDir)
	if err != nil {
		return nil, err
	}
	dataDir, err := absDir("DataDir", cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if cfg.Version == "" {
		return nil, fmt.Errorf("appbook: Version is empty")
	}
	c := config.New(appsDir, dataDir, cfg.Version)
	// FIXME: with no board, ExamplesDirs finds no inspirational/platform_<board> folder, so only
	// the common examples are served: the examples of each board are missing.
	plat := platform.Platform{}
	if catalog := c.AssetDir().Join("bricks-list.yaml"); catalog.NotExist() {
		return nil, fmt.Errorf("appbook: no bricks catalog for Version %s: %s is missing", cfg.Version, catalog)
	}
	bricksIndex, err := bricksindex.Load(plat, c.AssetDir())
	if err != nil {
		return nil, fmt.Errorf("failed to load the bricks catalog: %w", err)
	}
	// The third-party bricks installed in DataDir, and the bricks index downloaded in it.
	bricksIndex = bricksIndex.WithInstalledBricks(c.BricksDir())
	remoteIndex := bricksindex.NewRemoteIndex(c.BricksIndexDir())
	return httpapi.NewRouter(
		appid.NewAppProvider(c, plat),
		bricksIndex,
		bricks.NewService(bricks.NoModelLookup, bricksIndex, remoteIndex),
		c,
		plat,
		// FIXME: in the browser (GOOS=js) a third-party brick cannot be installed. A download is a
		// fetch, and the browser reads its response only if it has Access-Control-Allow-Origin:
		// - the brick archives are GitHub release assets, and neither github.com (302) nor
		//   release-assets.githubusercontent.com (200) sends that header;
		// - the bricks index on downloads.arduino.cc sends "*", but the User-Agent header asks
		//   for a preflight, and OPTIONS there answers 403.
		// It needs the archives mirrored on a host that sends the header, or a proxy of the host
		// app. Native App Lab has no CORS: there the install works.
		bricksindex.DownloadConfig("arduino-app-cli-appbook"),
		httpapi.NoHooks,
	), nil
}

func absDir(field, dir string) (*paths.Path, error) {
	if dir == "" {
		return nil, fmt.Errorf("appbook: %s is empty", field)
	}
	abs, err := paths.New(dir).Abs()
	if err != nil {
		return nil, fmt.Errorf("appbook: %s %q: %w", field, dir, err)
	}
	return abs, nil
}
