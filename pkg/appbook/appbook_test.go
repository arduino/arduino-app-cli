// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package appbook

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

	// The first default app writes a file that is not there yet.
	rec = serve("PATCH", "/v1/apps/"+renamed.ID, `{"default":true}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"default":true`)

	// An exported app imports back: its zip has a root folder, with slashes on every OS.
	rec = serve("GET", "/v1/apps/"+renamed.ID+"/export", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	part, err := mw.CreateFormFile("file", "app2.zip")
	require.NoError(t, err)
	_, err = part.Write(rec.Body.Bytes())
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	req := httptest.NewRequest("POST", "/v1/apps/import", &form)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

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
	_, err = New(Config{AppsDir: t.TempDir(), DataDir: t.TempDir(), Version: testVersion})
	require.ErrorContains(t, err, "no bricks catalog for Version "+testVersion)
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

	writeThirdPartyIndex(t, filepath.Join(tmp, "data"))

	router, err := New(Config{AppsDir: filepath.Join(tmp, "apps"), DataDir: filepath.Join(tmp, "data"), Version: testVersion})
	require.NoError(t, err)
	serve := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		// A plain recorder has no write deadline, as the writer of an in-process or wasm host.
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	rec := serve("POST", "/v1/apps", `{"name":"app1"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var created struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	configure := func() *httptest.ResponseRecorder {
		return serve("PUT", "/v1/apps/"+created.ID+"/bricks/acme:weather", `{"version":"1.0.0","variables":{"CITY":"Rome"}}`)
	}

	// Before the download its variables are not known: it cannot be configured.
	rec = configure()
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	// The download needs no board: no images are pulled.
	rec = serve("PUT", "/v1/bricks/acme:weather?version=1.0.0", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"already_installed":false`)

	rec = configure()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = serve("GET", "/v1/apps/"+created.ID, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"id":"acme:weather","name":"Weather"`)
	require.Contains(t, rec.Body.String(), `"status":"installed"`)

	rec = serve("GET", "/v1/bricks/acme:weather", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The uninstall needs no board either, and the brick cannot be configured anymore.
	rec = serve("DELETE", "/v1/bricks/acme:weather", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.JSONEq(t, `{"id":"acme:weather","versions":["1.0.0"],"warnings":[]}`, rec.Body.String())
	rec = serve("DELETE", "/v1/bricks/acme:weather", "")
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	rec = configure()
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestNewLocalBricks(t *testing.T) {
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

	rec = serve("POST", "/v1/apps/"+created.ID+"/bricks", `{"name":"sensor"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var brick struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &brick))

	rec = serve("POST", "/v1/apps/"+created.ID+"/bricks/"+brick.ID+"/rename", `{"name":"probe"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "probe")
}

// writeThirdPartyIndex saves in dataDir a fresh bricks index, so that nothing is downloaded but
// the release of acme:weather, a third-party brick with the variable CITY.
func writeThirdPartyIndex(t *testing.T, dataDir string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("src/acme/weather/brick_config.yaml")
	require.NoError(t, err)
	_, err = f.Write([]byte("id: acme:weather\nname: Weather\nvariables:\n  - name: CITY\n    default_value: x\n"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	archive := buf.Bytes()
	hash := sha256.Sum256(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	index, err := json.Marshal(map[string]any{"bricks": []map[string]any{{
		"id": "acme:weather", "namespace": "acme", "author": "Acme", "name": "Weather",
		"releases": []map[string]any{{"version": "1.0.0", "url": srv.URL + "/weather.zip", "hash": hex.EncodeToString(hash[:]), "size": len(archive)}},
	}}})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "brick-index.json"), index, 0o600))
}
