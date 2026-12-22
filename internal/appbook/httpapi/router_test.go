// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"
	"go.bug.st/downloader/v3"
	"go.bug.st/f"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

func TestRouter(t *testing.T) {
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	plat := platform.Platform{BoardName: "unoq"}
	idProvider := appid.NewAppProvider(cfg, plat)
	var hooks Hooks
	routerHooks := NoHooks
	routerHooks.AppsStatus = func(ctx context.Context) (map[string]appbook.Status, error) {
		return hooks.AppsStatus(ctx)
	}
	routerHooks.AppStatus = func(ctx context.Context, a app.ArduinoApp) appbook.Status {
		return hooks.AppStatus(ctx, a)
	}
	routerHooks.CheckAppNotRunning = func(ctx context.Context, a app.ArduinoApp) error {
		return hooks.CheckAppNotRunning(ctx, a)
	}
	routerHooks.DestroyApp = func(ctx context.Context, a app.ArduinoApp) error {
		return hooks.DestroyApp(ctx, a)
	}
	router := NewRouter(idProvider, &bricksindex.BricksIndex{}, bricks.NewService(bricks.NoModelLookup, &bricksindex.BricksIndex{}, nil), cfg, plat, downloader.Config{}, routerHooks)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	rec := serve("POST", "/v1/apps", `{"name":"app1","icon":"😃"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	appPath := "/v1/apps/" + created.ID
	app1 := tmp.Join("apps", "app1")

	t.Run("the list and the details have the hook status", func(t *testing.T) {
		hooks.AppsStatus = func(context.Context) (map[string]appbook.Status, error) {
			return map[string]appbook.Status{app1.String(): appbook.StatusRunning}, nil
		}
		hooks.AppStatus = func(context.Context, app.ArduinoApp) appbook.Status { return appbook.StatusRunning }
		rec := serve("GET", "/v1/apps?filter=apps", "")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"name":"app1"`)
		require.Contains(t, rec.Body.String(), `"status":"running"`)

		rec = serve("GET", "/v1/apps?filter=apps&status=stopped", "")
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), `"name":"app1"`)

		rec = serve("GET", appPath, "")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"status":"running"`)
	})

	t.Run("an app missing from the hook status never ran", func(t *testing.T) {
		hooks.AppsStatus = func(context.Context) (map[string]appbook.Status, error) {
			return map[string]appbook.Status{}, nil
		}
		rec := serve("GET", "/v1/apps?filter=apps", "")
		require.Contains(t, rec.Body.String(), `"status":"uninitialized"`)
	})

	t.Run("an unknown status is omitted", func(t *testing.T) {
		hooks.AppsStatus = NoHooks.AppsStatus
		hooks.AppStatus = NoHooks.AppStatus
		rec := serve("GET", "/v1/apps?filter=apps", "")
		require.Contains(t, rec.Body.String(), `"name":"app1"`)
		require.NotContains(t, rec.Body.String(), `"status"`)
		rec = serve("GET", appPath, "")
		require.Equal(t, http.StatusOK, rec.Code)
		require.NotContains(t, rec.Body.String(), `"status"`)
	})

	t.Run("a status error lists the app uninitialized", func(t *testing.T) {
		hooks.AppsStatus = func(context.Context) (map[string]appbook.Status, error) {
			return map[string]appbook.Status{}, errors.New("docker down")
		}
		rec := serve("GET", "/v1/apps?filter=apps", "")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `"status":"uninitialized"`)
	})

	t.Run("an invalid name is rejected before the hook", func(t *testing.T) {
		hooks.CheckAppNotRunning = func(context.Context, app.ArduinoApp) error { return errors.New("docker down") }
		rec := serve("PATCH", appPath, `{"name":"!!!"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	})

	t.Run("a running app is not renamed", func(t *testing.T) {
		hooks.CheckAppNotRunning = func(context.Context, app.ArduinoApp) error { return appbook.ErrAppRunning }
		rec := serve("PATCH", appPath, `{"name":"app2"}`)
		require.Equal(t, http.StatusConflict, rec.Code)
		require.True(t, app1.Exist())

		// Only the rename is refused: other fields can still be edited.
		rec = serve("PATCH", appPath, `{"description":"running"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})

	hooks.CheckAppNotRunning = func(context.Context, app.ArduinoApp) error { return nil }
	rec = serve("PATCH", appPath, `{"description":"edited"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"description":"edited"`)

	t.Run("a hook error stops the delete", func(t *testing.T) {
		hooks.DestroyApp = func(context.Context, app.ArduinoApp) error { return errors.New("busy") }
		rec := serve("DELETE", "/v1/apps/"+created.ID, "")
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.True(t, app1.Exist())
	})

	var deleted bool
	hooks.DestroyApp = func(context.Context, app.ArduinoApp) error { deleted = true; return nil }
	rec = serve("DELETE", "/v1/apps/"+created.ID, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, deleted)
	require.False(t, app1.Exist())
}

func TestRouterWithoutStatus(t *testing.T) {
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	plat := platform.Platform{BoardName: "unoq"}
	idProvider := appid.NewAppProvider(cfg, plat)
	_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "app1"}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.NoError(t, err)
	router := NewRouter(idProvider, &bricksindex.BricksIndex{}, bricks.NewService(bricks.NoModelLookup, &bricksindex.BricksIndex{}, nil), cfg, plat, downloader.Config{}, NoHooks)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/apps/"+f.Must(idProvider.ParseID("user:app1")).String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"name":"app1"`)
	require.NotContains(t, rec.Body.String(), `"status"`)
}

// The details take the status of the app from AppStatus, the list from AppsStatus: an app whose
// containers make no status is missing from AppsStatus but has a status in its details.
func TestRouterAppStatus(t *testing.T) {
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	plat := platform.Platform{BoardName: "unoq"}
	idProvider := appid.NewAppProvider(cfg, plat)
	_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "app1"}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.NoError(t, err)
	hooks := NoHooks
	hooks.AppsStatus = func(context.Context) (map[string]appbook.Status, error) { return map[string]appbook.Status{}, nil }
	hooks.AppStatus = func(context.Context, app.ArduinoApp) appbook.Status { return appbook.StatusStopped }
	router := NewRouter(idProvider, &bricksindex.BricksIndex{}, bricks.NewService(bricks.NoModelLookup, &bricksindex.BricksIndex{}, nil), cfg, plat, downloader.Config{}, hooks)
	id := f.Must(idProvider.ParseID("user:app1")).String()

	for _, req := range []*http.Request{
		httptest.NewRequest("GET", "/v1/apps/"+id, nil),
		httptest.NewRequest("PATCH", "/v1/apps/"+id, strings.NewReader(`{"description":"d"}`)),
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"status":"stopped"`)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/apps", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"status":"uninitialized"`)
}

func TestRegisterPanicsOnANilHook(t *testing.T) {
	cfg := config.New(paths.New(t.TempDir()), paths.New(t.TempDir()), config.RunnerVersion)
	idProvider := appid.NewAppProvider(cfg, platform.Platform{})
	hooks := NoHooks
	hooks.DestroyApp = nil
	require.PanicsWithValue(t, "httpapi: the hook DestroyApp is nil", func() {
		Register(http.NewServeMux(), idProvider, &bricksindex.BricksIndex{}, bricks.NewService(bricks.NoModelLookup, &bricksindex.BricksIndex{}, nil), cfg, platform.Platform{}, downloader.Config{}, hooks)
	})
}
