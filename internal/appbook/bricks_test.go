// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package appbook

import (
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

func TestInstalledBrickImages(t *testing.T) {
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	for version, image := range map[string]string{"1.0.0": "ghcr.io/acme/camera:1.0.0", "1.2.0": "ghcr.io/acme/camera:1.2.0"} {
		srcDir := cfg.BricksDir().Join("acme", "camera", version, "src", "acme", "camera")
		require.NoError(t, srcDir.MkdirAll())
		require.NoError(t, srcDir.Join("brick_config.yaml").WriteFile([]byte("id: acme:camera\n")))
		require.NoError(t, srcDir.Join("brick_compose.yaml").WriteFile([]byte("services:\n  camera:\n    image: "+image+"\n")))
	}
	loader, err := bricksindex.NewLoader(platform.Platform{}, paths.New(t.TempDir()), cfg.BricksDir(), nil)
	require.NoError(t, err)
	bricksIndex := loader.Load()
	images := func(version *semver.Version) map[string][]string {
		res, err := InstalledBrickImages(cfg, bricksIndex, "acme:camera", version, func(msg string) {
			t.Errorf("unexpected warning: %s", msg)
		})
		require.NoError(t, err)
		return res
	}

	// The version is compared as semver: 1.2 is the version installed in the folder 1.2.0.
	require.Equal(t, map[string][]string{"1.2.0": {"ghcr.io/acme/camera:1.2.0"}}, images(semver.MustParse("1.2")))
	require.Equal(t, map[string][]string{
		"1.0.0": {"ghcr.io/acme/camera:1.0.0"},
		"1.2.0": {"ghcr.io/acme/camera:1.2.0"},
	}, images(nil))
	require.Nil(t, images(semver.MustParse("2.0.0")), "a version that is not installed")
}
