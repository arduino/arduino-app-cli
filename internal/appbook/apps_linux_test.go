// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package appbook

import (
	"os"
	"syscall"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func createTestApp(t *testing.T) (config.Configuration, *appid.Provider, *app.ArduinoApp) {
	t.Helper()
	tmpDir := paths.New(t.TempDir())
	cfg := config.New(tmpDir.Join("apps"), tmpDir.Join("data"), config.RunnerVersion)
	require.NoError(t, cfg.AppsDir().MkdirAll())
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)
	created, err := CreateApp(CreateAppRequest{Name: "old"}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.NoError(t, err)
	a, err := app.Load(created.ID.ToPath())
	require.NoError(t, err)
	return cfg, idProvider, &a
}

func makeReadOnly(t *testing.T, dir *paths.Path) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores the permissions")
	}
	require.NoError(t, os.Chmod(dir.String(), 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir.String(), 0o755) })
}

func TestRenameAppFailures(t *testing.T) {
	t.Run("the folder is not renamed if app.yaml cannot be saved", func(t *testing.T) {
		cfg, _, a := createTestApp(t)
		oldPath := a.FullPath
		makeReadOnly(t, oldPath)

		require.Error(t, EditApp(AppEditRequest{Name: new("renamed")}, a, cfg))
		require.True(t, oldPath.Exist())
		require.False(t, cfg.AppsDir().Join("renamed").Exist())
	})

	t.Run("app.yaml is restored if the folder cannot be renamed", func(t *testing.T) {
		cfg, _, a := createTestApp(t)
		before, err := a.GetDescriptorPath().ReadFile()
		require.NoError(t, err)
		makeReadOnly(t, cfg.AppsDir())

		require.Error(t, EditApp(AppEditRequest{Name: new("renamed")}, a, cfg))
		after, err := a.GetDescriptorPath().ReadFile()
		require.NoError(t, err)
		require.Equal(t, string(before), string(after))
	})
}

func TestCloneAppIsHiddenUntilComplete(t *testing.T) {
	cfg, idProvider, a := createTestApp(t)
	id, err := idProvider.IDFromPath(a.FullPath)
	require.NoError(t, err)
	// The copy of a pipe blocks until the test writes to it.
	pipe := a.FullPath.Join("pipe").String()
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))

	done := make(chan error, 1)
	go func() {
		_, err := CloneApp(CloneAppRequest{FromID: id, Name: new("cloned")}, idProvider, cfg)
		done <- err
	}()

	writer, err := os.OpenFile(pipe, os.O_WRONLY, 0)
	require.NoError(t, err)
	clonedPath := cfg.AppsDir().Join("cloned")
	visible := clonedPath.Exist()
	require.NoError(t, writer.Close())
	require.NoError(t, <-done)
	require.False(t, visible)

	cloned, err := app.Load(clonedPath)
	require.NoError(t, err)
	require.Equal(t, "cloned", cloned.Name)
	entries, err := cfg.AppsDir().ReadDir()
	require.NoError(t, err)
	require.Len(t, entries, 2, "the temporary folder must be removed")
}
