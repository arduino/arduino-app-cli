// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/assert"
	"go.bug.st/downloader/v3"

	"github.com/arduino/arduino-app-cli/internal/appbook/httpapi"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// The routes of the daemon and of appbook share one mux: a wrong method answers 405 on both.
func TestNewHTTPRouterMethodNotAllowed(t *testing.T) {
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	plat := platform.Platform{BoardName: "unoq"}
	idProvider := appid.NewAppProvider(cfg, plat)
	bricksIndex := &bricksindex.BricksIndex{}
	router := NewHTTPRouter(func(mux *http.ServeMux) {
		httpapi.Register(mux, idProvider, bricksIndex, bricks.NewService(bricks.NoModelLookup, bricksIndex, nil),
			cfg, plat, downloader.Config{}, httpapi.NoHooks)
	}, nil, "test", nil, nil, nil, bricksIndex, nil, idProvider, plat, cfg, nil, nil)

	for _, tt := range []struct{ method, path, allow string }{
		{http.MethodPost, "/v1/version", "GET, HEAD"},
		{http.MethodGet, "/v1/apps/x/start", "POST"},
		{http.MethodPut, "/v1/apps", "GET, HEAD, POST"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "%s %s", tt.method, tt.path)
		assert.Equal(t, tt.allow, rec.Header().Get("Allow"), "%s %s", tt.method, tt.path)
	}
}
