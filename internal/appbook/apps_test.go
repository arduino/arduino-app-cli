// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package appbook

import (
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

var (
	unoQPlatform   = platform.Platform{BoardName: "unoq"}
	unkownPlatform = platform.Platform{}
)

// Apps are files: created, listed, shown, renamed and deleted.
func TestAppCRUD(t *testing.T) {
	tmpDir := paths.New(t.TempDir())
	t.Setenv("ARDUINO_APP_CLI__APPS_DIR", tmpDir.Join("apps").String())
	t.Setenv("ARDUINO_APP_CLI__DATA_DIR", tmpDir.Join("data").String())
	cfg, err := config.NewFromEnv()
	require.NoError(t, err)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)
	bricks := &bricksindex.BricksIndex{}

	created, err := CreateApp(CreateAppRequest{Name: "app1", Icon: "😃"}, bricks, idProvider, cfg)
	require.NoError(t, err)

	list, err := ListApps(ListAppRequest{ShowApps: true}, idProvider, bricks, cfg, unoQPlatform)
	require.NoError(t, err)
	require.Len(t, list.Apps, 1)
	require.Equal(t, created.ID, list.Apps[0].ID)

	a, err := app.Load(created.ID.ToPath())
	require.NoError(t, err)
	details, err := AppDetails(a, "", bricks, idProvider, cfg)
	require.NoError(t, err)
	require.Equal(t, "app1", details.Name)

	name := "app2"
	require.NoError(t, EditApp(AppEditRequest{Name: &name}, &a, cfg))
	require.Equal(t, "app2", a.Name)

	require.NoError(t, DeleteApp(a))
	list, err = ListApps(ListAppRequest{ShowApps: true}, idProvider, bricks, cfg, unoQPlatform)
	require.NoError(t, err)
	require.Empty(t, list.Apps)
}

func TestRenameDefaultApp(t *testing.T) {
	setup := func(t *testing.T) (config.Configuration, *app.ArduinoApp, *app.ArduinoApp) {
		tmpDir := paths.New(t.TempDir())
		t.Setenv("ARDUINO_APP_CLI__APPS_DIR", tmpDir.Join("apps").String())
		t.Setenv("ARDUINO_APP_CLI__DATA_DIR", tmpDir.Join("data").String())
		cfg, err := config.NewFromEnv()
		require.NoError(t, err)
		require.NoError(t, cfg.EnsureFolders())

		create := func(name string) *app.ArduinoApp {
			created, err := CreateApp(CreateAppRequest{Name: name}, &bricksindex.BricksIndex{}, appid.NewAppProvider(cfg, unoQPlatform), cfg)
			require.NoError(t, err)
			a, err := app.Load(created.ID.ToPath())
			require.NoError(t, err)
			return &a
		}
		defaultApp, otherApp := create("meteo"), create("other")
		require.NoError(t, SetDefaultApp(defaultApp, cfg))
		return cfg, defaultApp, otherApp
	}
	readDefault := func(t *testing.T, cfg config.Configuration) string {
		data, err := cfg.DataDir().Join(defaultAppFileName).ReadFile()
		require.NoError(t, err)
		return string(data)
	}

	t.Run("renaming another app leaves it untouched", func(t *testing.T) {
		cfg, defaultApp, otherApp := setup(t)
		require.NoError(t, EditApp(AppEditRequest{Name: new("renamed")}, otherApp, cfg))
		require.Equal(t, defaultApp.FullPath.String(), readDefault(t, cfg))
	})

	t.Run("isDefaultApp", func(t *testing.T) {
		cfg, defaultApp, otherApp := setup(t)
		require.True(t, isDefaultApp(defaultApp, cfg))
		require.False(t, isDefaultApp(otherApp, cfg))

		file := cfg.DataDir().Join(defaultAppFileName)
		require.NoError(t, file.WriteFile(nil))
		require.False(t, isDefaultApp(defaultApp, cfg))
		require.True(t, file.Exist())

		require.NoError(t, file.Remove())
		require.False(t, isDefaultApp(defaultApp, cfg))
	})
}
