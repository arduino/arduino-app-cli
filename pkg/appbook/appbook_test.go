// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package appbook

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// testVersion is the runner version of the catalogs of the tests.
const testVersion = "0.14.1"

// The CRUD over HTTP, as a caller of the package sees it.
func TestNew(t *testing.T) {
	tmp := t.TempDir()
	assets := filepath.Join(tmp, "data", "assets", testVersion)
	require.NoError(t, os.MkdirAll(assets, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(assets, "bricks-list.yaml"), []byte("bricks: []\n"), 0o600))
	router, err := New(Config{AppsDir: filepath.Join(tmp, "apps"), DataDir: filepath.Join(tmp, "data"), Version: testVersion})
	require.NoError(t, err)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	rec := serve("POST", "/v1/apps", `{"name":"app1"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	rec = serve("GET", "/v1/apps?filter=apps", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"name":"app1"`)

	rec = serve("PATCH", "/v1/apps/"+created.ID, `{"name":"app2"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var renamed struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &renamed))
	require.DirExists(t, filepath.Join(tmp, "apps", "app2"))

	rec = serve("GET", "/v1/apps/"+renamed.ID, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"name":"app2"`)

	rec = serve("DELETE", "/v1/apps/"+renamed.ID, "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoDirExists(t, filepath.Join(tmp, "apps", "app2"))
}

func TestNewRejectsBadConfig(t *testing.T) {
	_, err := New(Config{})
	require.ErrorContains(t, err, "AppsDir is empty")
	_, err = New(Config{AppsDir: t.TempDir()})
	require.ErrorContains(t, err, "DataDir is empty")
	_, err = New(Config{AppsDir: t.TempDir(), DataDir: t.TempDir()})
	require.ErrorContains(t, err, "Version is empty")
}

func TestNewReadsTheCatalogOfVersion(t *testing.T) {
	tmp := t.TempDir()
	writeCatalog := func(version, brickID string) {
		dir := filepath.Join(tmp, "data", "assets", version)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "bricks-list.yaml"),
			[]byte("bricks:\n- id: "+brickID+"\n  name: "+brickID+"\n"), 0o600))
	}
	writeCatalog(testVersion, "arduino:current")
	writeCatalog("0.0.1", "arduino:old")
	router, err := New(Config{AppsDir: filepath.Join(tmp, "apps"), DataDir: filepath.Join(tmp, "data"), Version: testVersion})
	require.NoError(t, err)
	status := func(path string) int {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code
	}
	require.Equal(t, http.StatusOK, status("/v1/bricks/arduino:current"))
	require.Equal(t, http.StatusNotFound, status("/v1/bricks/arduino:old"))
}

func TestNewRelativeDirs(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Join("data", "assets", testVersion), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join("data", "assets", testVersion, "bricks-list.yaml"), []byte("bricks: []\n"), 0o600))
	router, err := New(Config{AppsDir: "apps", DataDir: "data", Version: testVersion})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/apps", strings.NewReader(`{"name":"app1"}`)))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	id, err := base64.RawURLEncoding.DecodeString(created.ID)
	require.NoError(t, err)
	require.Equal(t, "user:app1", string(id))
}

func TestNewThirdPartyBricks(t *testing.T) {
	tmp := t.TempDir()
	assets := filepath.Join(tmp, "data", "assets", testVersion)
	require.NoError(t, os.MkdirAll(assets, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(assets, "bricks-list.yaml"), []byte("bricks: []\n"), 0o600))
	// A third-party brick installed in DataDir, as the daemon installs it.
	installed := filepath.Join(tmp, "data", "bricks", "acme", "weather", "1.0.0", "src", "acme", "weather")
	require.NoError(t, os.MkdirAll(installed, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(installed, "brick_config.yaml"),
		[]byte("id: acme:weather\nname: Weather\nvariables:\n  - name: CITY\n    default_value: x\n"), 0o600))

	router, err := New(Config{AppsDir: filepath.Join(tmp, "apps"), DataDir: filepath.Join(tmp, "data"), Version: testVersion})
	require.NoError(t, err)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	rec := serve("POST", "/v1/apps", `{"name":"app1"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	rec = serve("GET", "/v1/bricks/acme:weather", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"name":"Weather"`)

	// Only an installed brick can be configured.
	rec = serve("PUT", "/v1/apps/"+created.ID+"/bricks/acme:weather", `{"version":"1.0.0","variables":{"CITY":"Rome"}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = serve("GET", "/v1/apps/"+created.ID, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"id":"acme:weather","name":"Weather"`)
	require.Contains(t, rec.Body.String(), `"status":"installed"`)
}
