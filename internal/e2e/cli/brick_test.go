// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"encoding/json"
	"os/exec"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/e2e"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
)

// TestAppBrick creates, adds and removes bricks of an app through the CLI, no daemon involved.
func TestAppBrick(t *testing.T) {
	cli := e2e.NewArduinoAppCLI(t)
	t.Cleanup(cli.CleanUp)

	stdout, stderr, err := cli.Run(t.Context(), "app", "new", "brick-app", "--no-sketch")
	require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)
	appDir := cli.AppsDir().Join("brick-app")

	listedBricks := func(t *testing.T) []app.Brick {
		t.Helper()
		a, err := app.Load(appDir)
		require.NoError(t, err)
		return a.Descriptor.Bricks
	}
	requireExitCode := func(t *testing.T, err error, want feedback.ExitCode) {
		t.Helper()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, int(want), exitErr.ExitCode())
	}

	t.Run("new creates a local brick and does not add it", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "new", appDir.String(), "My Sensor", "--format", "json")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)

		var result struct {
			Brick string `json:"brick"`
			Path  string `json:"path"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &result))
		require.Equal(t, "my_sensor", result.Brick)
		require.True(t, appDir.Join("bricks", "my_sensor", "brick_config.yaml").Exist())
		require.Empty(t, listedBricks(t))
	})

	t.Run("new disambiguates id when another name normalizes to the same id", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "new", appDir.String(), "my-sensor", "--format", "json")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)

		var result struct {
			Brick string `json:"brick"`
			Path  string `json:"path"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &result))
		require.Equal(t, "my_sensor_2", result.Brick)
		require.True(t, appDir.Join("bricks", "my_sensor_2", "brick_config.yaml").Exist())
	})

	t.Run("new disambiguates id when the id exists in a folder with another name", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "new", appDir.String(), "original")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)
		require.NoError(t, appDir.Join("bricks", "original", "brick_config.yaml").WriteFile([]byte("id: changed\nname: Changed\n")))

		stdout, stderr, err = cli.Run(t.Context(), "app", "brick", "new", appDir.String(), "changed", "--format", "json")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)

		var result struct {
			Brick string `json:"brick"`
			Path  string `json:"path"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &result))
		require.Equal(t, "changed_2", result.Brick)
		require.True(t, appDir.Join("bricks", "changed_2", "brick_config.yaml").Exist())
		require.False(t, appDir.Join("bricks", "changed").Exist())
	})

	t.Run("add lists a local brick", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "add", appDir.String(), "my_sensor")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)
		require.Equal(t, []app.Brick{{ID: "my_sensor"}}, listedBricks(t))
	})

	t.Run("add fails to pin a local brick to a version", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "new", appDir.String(), "pinned")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)

		_, _, err = cli.Run(t.Context(), "app", "brick", "add", appDir.String(), "pinned@1.0.0")
		requireExitCode(t, err, feedback.ErrBadArgument)
		require.False(t, slices.ContainsFunc(listedBricks(t), func(b app.Brick) bool { return b.ID == "pinned" }))
	})

	t.Run("add fails when the app lists the brick", func(t *testing.T) {
		_, stderr, err := cli.Run(t.Context(), "app", "brick", "add", appDir.String(), "my_sensor")
		requireExitCode(t, err, feedback.ErrBadArgument)
		require.Contains(t, stderr, `The app already lists the brick "my_sensor"`)
	})

	t.Run("add lists an index brick that is not installed, with its version", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "add", appDir.String(), "acme:camera@1.0.0", "--format", "json")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)
		require.JSONEq(t, `{"brick":"acme:camera","version":"1.0.0"}`, stdout)
		require.Contains(t, listedBricks(t), app.Brick{ID: "acme:camera", Version: "1.0.0"})
	})

	t.Run("add fails on an invalid brick", func(t *testing.T) {
		_, stderr, err := cli.Run(t.Context(), "app", "brick", "add", appDir.String(), "acme:other@not-a-version")
		requireExitCode(t, err, feedback.ErrBadArgument)
		require.Contains(t, stderr, "invalid version")
	})

	t.Run("remove unlists a local brick and keeps its folder", func(t *testing.T) {
		stdout, stderr, err := cli.Run(t.Context(), "app", "brick", "remove", appDir.String(), "my_sensor")
		require.NoError(t, err, "stdout: %s\nstderr: %s", stdout, stderr)
		require.Equal(t, []app.Brick{{ID: "acme:camera", Version: "1.0.0"}}, listedBricks(t))
		require.True(t, appDir.Join("bricks", "my_sensor").Exist())
	})

	t.Run("remove fails when the app does not list the brick", func(t *testing.T) {
		_, stderr, err := cli.Run(t.Context(), "app", "brick", "remove", appDir.String(), "my_sensor")
		requireExitCode(t, err, feedback.ErrBadArgument)
		require.Contains(t, stderr, `The app does not list the brick "my_sensor"`)
	})
}
