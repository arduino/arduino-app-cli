// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// uninstallBrick calls the route with the hooks.
func uninstallBrick(t *testing.T, cfg config.Configuration, hooks Hooks, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, target, nil)
	req.SetPathValue("brickID", strings.TrimPrefix(strings.SplitN(target, "?", 2)[0], "/v1/bricks/"))
	assetDir := paths.New(t.TempDir())
	require.NoError(t, bricksindex.WriteBricksList(assetDir, []bricksindex.Brick{{ID: "arduino:camera"}}))
	bricksLoader, err := bricksindex.NewLoader(platform.Platform{}, assetDir, cfg.BricksDir(), nil)
	require.NoError(t, err)
	HandleUninstallBrick(cfg, bricksLoader, hooks.CheckBrickNotInUse, hooks.RemoveBrickImages)(rec, req)
	return rec
}

func TestHandleUninstallBrick(t *testing.T) {
	installed := func(t *testing.T, versions ...string) config.Configuration {
		cfg := brickTestConfig(t, nil, "")
		for _, v := range versions {
			require.NoError(t, cfg.BricksDir().Join("acme", "camera", v).MkdirAll())
		}
		return cfg
	}

	// They are answered before the uninstall.
	tests := []struct {
		name       string
		target     string
		wantStatus int
		wantBody   string
	}{
		{"invalid id", "/v1/bricks/acme:Camera", http.StatusBadRequest, "invalid brick id"},
		{"id without namespace", "/v1/bricks/camera", http.StatusBadRequest, "invalid brick id"},
		{"built-in brick", "/v1/bricks/arduino:camera", http.StatusBadRequest, "the brick arduino:camera is built-in and cannot be uninstalled"},
		{"empty version", "/v1/bricks/acme:camera?version=", http.StatusBadRequest, "missing version"},
		{"invalid version", "/v1/bricks/acme:camera?version=v1", http.StatusBadRequest, "invalid version"},
		{"brick not installed", "/v1/bricks/acme:audio", http.StatusNotFound, "the brick acme:audio is not installed"},
		{"version not installed", "/v1/bricks/acme:camera?version=2.0.0", http.StatusNotFound, "the brick acme:camera@2.0.0 is not installed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := uninstallBrick(t, installed(t, "1.0.0"), NoHooks, tt.target)
			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.wantBody)
		})
	}

	t.Run("every version", func(t *testing.T) {
		cfg := installed(t, "1.0.0", "1.1.0")
		rec := uninstallBrick(t, cfg, NoHooks, "/v1/bricks/acme:camera")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"id":"acme:camera","versions":["1.0.0","1.1.0"],"warnings":[]}`, rec.Body.String())
		assert.True(t, cfg.BricksDir().Join("acme").NotExist())
	})

	t.Run("one version, compared as semver", func(t *testing.T) {
		cfg := installed(t, "1.0.0", "1.1.0")
		rec := uninstallBrick(t, cfg, NoHooks, "/v1/bricks/acme:camera?version=1.1")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"id":"acme:camera","versions":["1.1.0"],"warnings":[]}`, rec.Body.String())
		assert.True(t, cfg.BricksDir().Join("acme", "camera", "1.0.0").Exist())
	})

	t.Run("used by a running app", func(t *testing.T) {
		cfg := installed(t, "1.0.0")
		inUse := NoHooks
		inUse.CheckBrickNotInUse = func(context.Context, string, *semver.Version) error {
			return fmt.Errorf("%w: acme:camera@1.0.0 is used by the app at /apps/demo, stop the app first", bricksindex.ErrBrickInUse)
		}
		rec := uninstallBrick(t, cfg, inUse, "/v1/bricks/acme:camera")
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Contains(t, rec.Body.String(), "acme:camera@1.0.0 is used by the app at /apps/demo")
		assert.True(t, cfg.BricksDir().Join("acme", "camera", "1.0.0").Exist())
	})

	t.Run("hook failure", func(t *testing.T) {
		cfg := installed(t, "1.0.0")
		failing := NoHooks
		failing.CheckBrickNotInUse = func(context.Context, string, *semver.Version) error {
			return errors.New("docker unreachable")
		}
		rec := uninstallBrick(t, cfg, failing, "/v1/bricks/acme:camera")
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		var res BrickUninstallErrorResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
		assert.Contains(t, res.Details, "docker unreachable")
		assert.Empty(t, res.Versions)
		assert.Contains(t, rec.Body.String(), `"versions":[]`)
		assert.True(t, cfg.BricksDir().Join("acme", "camera", "1.0.0").Exist())
	})

	t.Run("hook warnings", func(t *testing.T) {
		cfg := installed(t, "1.0.0", "1.1.0")
		src := cfg.BricksDir().Join("acme", "camera", "1.0.0", "src", "acme", "camera")
		require.NoError(t, src.MkdirAll())
		require.NoError(t, src.Join("brick_config.yaml").WriteFile([]byte("id: acme:camera\n")))
		require.NoError(t, src.Join("brick_compose.yaml").WriteFile([]byte("services:\n  camera:\n    image: acme/camera:1.0.0\n")))
		images := map[string][]string{"1.0.0": {"acme/camera:1.0.0"}}
		hooks := NoHooks
		var gotImages map[string][]string
		var uninstalled []string
		hooks.RemoveBrickImages = func(_ context.Context, imagesByVersion map[string][]string, versions []string, warn func(string)) {
			gotImages, uninstalled = imagesByVersion, versions
			warn("image acme/camera:1.0.0 not removed")
		}
		rec := uninstallBrick(t, cfg, hooks, "/v1/bricks/acme:camera?version=1.0.0")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, images, gotImages, "RemoveBrickImages gets the images read before the uninstall")
		assert.Equal(t, []string{"1.0.0"}, uninstalled, "RemoveBrickImages runs on the versions uninstalled")
		assert.JSONEq(t, `{"id":"acme:camera","versions":["1.0.0"],"warnings":["image acme/camera:1.0.0 not removed"]}`, rec.Body.String())
	})

	t.Run("failure after some versions are removed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root moves a folder it cannot write")
		}
		cfg := installed(t, "1.0.0", "1.1.0")
		// Moving a folder to another parent writes its "..", so a folder that cannot be written
		// cannot be moved: 1.0.0 is uninstalled, then 1.1.0 fails.
		locked := cfg.BricksDir().Join("acme", "camera", "1.1.0")
		require.NoError(t, locked.Chmod(0o555))
		t.Cleanup(func() { _ = locked.Chmod(0o755) })

		rec := uninstallBrick(t, cfg, NoHooks, "/v1/bricks/acme:camera")
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		var res BrickUninstallErrorResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
		assert.Contains(t, res.Details, "uninstalling brick acme:camera@1.1.0")
		assert.NotContains(t, res.Details, "uninstalled:")
		assert.Equal(t, []string{"1.0.0"}, res.Versions)
		assert.True(t, cfg.BricksDir().Join("acme", "camera", "1.0.0").NotExist())
		assert.True(t, locked.Exist())
	})
}
