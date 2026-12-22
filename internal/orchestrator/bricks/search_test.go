// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
)

func TestSearch(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	dir := bricksDir.Join("acme", "weather", "1.0.0", "src", "acme", "weather")
	require.NoError(t, dir.MkdirAll())
	require.NoError(t, dir.Join("brick_config.yaml").WriteFile([]byte("id: acme:weather\nname: Weather\ndescription: nearby forecast\n"+
		"brick_repo: https://github.com/acme/weather-old\nlicense: Apache-2.0\n")))

	bricksIndex, err := bricksindex.Load(unoQPlatform, paths.New("testdata"))
	require.NoError(t, err)
	release := func(v string) bricksindex.RemoteRelease {
		return bricksindex.RemoteRelease{Version: semver.MustParse(v), Size: 10}
	}
	remoteIndex := &bricksindex.RemoteIndex{Bricks: []bricksindex.RemoteBrick{
		{ID: "acme:weather", Namespace: "acme", Name: "Weather", Description: "forecast with pwm", RepoURL: "https://github.com/acme/weather", License: "MIT", Releases: []bricksindex.RemoteRelease{release("1.0.0"), release("1.2.0")}},
		{ID: "acme:radio", Namespace: "acme", Name: "Radio", Description: "radio receiver", RepoURL: "https://github.com/acme/radio", License: "MPL-2.0", Releases: []bricksindex.RemoteRelease{release("0.1.0")}},
	}}
	svc := NewService(&modelsindex.ModelsIndex{}, bricksIndex.WithInstalledBricks(bricksDir), remoteIndex)

	find := func(res BrickListResult, id string) *BrickListItem {
		for i := range res.Bricks {
			if res.Bricks[i].ID == id {
				return &res.Bricks[i]
			}
		}
		return nil
	}

	t.Run("an installed brick is listed once, with the installed and the released versions", func(t *testing.T) {
		res := svc.List(unoQPlatform)
		n := 0
		for _, b := range res.Bricks {
			if b.ID == "acme:weather" {
				n++
			}
		}
		require.Equal(t, 1, n)
		weather := find(res, "acme:weather")
		require.Equal(t, "nearby forecast", weather.Description)
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Size: 10},
			{Version: "1.0.0", Installed: true, Size: 10},
		}, weather.Versions)
		// installed: from its brick_config.yaml, not the remote index
		require.Equal(t, "https://github.com/acme/weather-old", weather.RepoURL)
		require.Equal(t, "Apache-2.0", weather.License)
		radio := find(res, "acme:radio")
		require.NotNil(t, radio)
		require.Equal(t, "https://github.com/acme/radio", radio.RepoURL)
		require.Equal(t, "MPL-2.0", radio.License)
	})

	t.Run("an installed brick matches on its remote fields", func(t *testing.T) {
		res := svc.Search("pwm", unoQPlatform)
		require.Len(t, res.Bricks, 1)
		require.Equal(t, "acme:weather", res.Bricks[0].ID)
		require.Equal(t, bricksindex.Index, res.Bricks[0].Source)
		require.Equal(t, "1.0.0", res.Bricks[0].Versions[1].Version)
		require.True(t, res.Bricks[0].Versions[1].Installed)
	})

	t.Run("an installed brick matches on its local fields", func(t *testing.T) {
		res := svc.Search("nearby", unoQPlatform)
		require.Len(t, res.Bricks, 1)
		require.Equal(t, "acme:weather", res.Bricks[0].ID)
	})

	t.Run("a brick not installed matches on its remote fields", func(t *testing.T) {
		res := svc.Search("receiver", unoQPlatform)
		require.Len(t, res.Bricks, 1)
		require.Equal(t, "acme:radio", res.Bricks[0].ID)
		require.Equal(t, bricksindex.Index, res.Bricks[0].Source)
		require.Empty(t, res.Bricks[0].Versions[0].Installed)
	})

	t.Run("a built-in brick matches on its fields", func(t *testing.T) {
		res := svc.Search("sql", unoQPlatform)
		require.Len(t, res.Bricks, 1)
		require.Equal(t, bricksindex.BuiltIn, res.Bricks[0].Source)
		require.Empty(t, res.Bricks[0].RepoURL)
		require.Empty(t, res.Bricks[0].License)
	})

	t.Run("details carry the repository and the license of the installed brick, or of the remote index", func(t *testing.T) {
		t.Setenv("ARDUINO_APP_CLI__APPS_DIR", t.TempDir())
		t.Setenv("ARDUINO_APP_CLI__DATA_DIR", t.TempDir())
		cfg, err := config.NewFromEnv()
		require.NoError(t, err)
		idProvider := appid.NewAppProvider(cfg, unoQPlatform)

		installed, err := svc.BricksDetails(t.Context(), "acme:weather", idProvider, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Equal(t, "https://github.com/acme/weather-old", installed.RepoURL)
		require.Equal(t, "Apache-2.0", installed.License)

		notInstalled, err := svc.BricksDetails(t.Context(), "acme:radio", idProvider, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Equal(t, "https://github.com/acme/radio", notInstalled.RepoURL)
		require.Equal(t, "MPL-2.0", notInstalled.License)
	})
}
