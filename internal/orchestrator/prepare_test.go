// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/containerd/errdefs"
	"github.com/docker/cli/cli/command"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

type preparedImageClient struct {
	client.APIClient
	inspect func(string) error
}

func (c preparedImageClient) ImageInspect(_ context.Context, image string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	return client.ImageInspectResult{}, c.inspect(image)
}

type preparedImageCLI struct {
	command.Cli
	docker client.APIClient
}

func (c preparedImageCLI) Client() client.APIClient { return c.docker }

func TestCheckImages(t *testing.T) {
	daemonError := errors.New("cannot reach Docker")
	for _, tc := range []struct {
		name       string
		inspectErr error
		wantErr    error
	}{
		{name: "local image with implicit latest"},
		{name: "missing image", inspectErr: errdefs.ErrNotFound, wantErr: ErrNotPrepared},
		{name: "daemon failure", inspectErr: daemonError, wantErr: daemonError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := preparedImageCLI{docker: preparedImageClient{inspect: func(image string) error {
				require.Equal(t, "viktoruj/ping_pong", image)
				return tc.inspectErr
			}}}
			prj := &types.Project{Services: types.Services{
				"main": {Image: "viktoruj/ping_pong"},
			}}
			err := checkImages(t.Context(), docker, prj, nil)
			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.wantErr)
			}
		})
	}
}

// TestAnImageUsedByAContainerIsNotInspected checks that an image used by an existing container is not inspected.
func TestAnImageUsedByAContainerIsNotInspected(t *testing.T) {
	containers := []container.Summary{
		{Image: "app-bricks/python-apps-base:1.0.0"},
		// The name was moved to another image: the engine lists the container under the id
		{Image: "sha256:0a1b2c"},
	}

	require.Equal(t,
		[]string{"influxdb:2.9-alpine", "app-bricks/python-apps-base:1.0.1"},
		imagesToCheck([]string{"app-bricks/python-apps-base:1.0.0", "influxdb:2.9-alpine", "app-bricks/python-apps-base:1.0.1"}, containers))
	require.Equal(t, []string{"busybox"}, imagesToCheck([]string{"busybox"}, nil))

	docker := preparedImageCLI{docker: preparedImageClient{inspect: func(image string) error {
		require.Equal(t, "influxdb:2.9-alpine", image, "only the image no container uses is inspected")
		return errdefs.ErrNotFound
	}}}
	prj := &types.Project{Services: types.Services{
		"main":    {Image: "app-bricks/python-apps-base:1.0.0"},
		"sidecar": {Image: "influxdb:2.9-alpine"},
	}}
	require.NoError(t, checkImages(t.Context(), docker, &types.Project{Services: types.Services{"main": prj.Services["main"]}}, containers))
	require.ErrorIs(t, checkImages(t.Context(), docker, prj, containers), ErrNotPrepared)
}

func TestPrepareModelsSkipsWhatItShould(t *testing.T) {
	bricksIndex := &bricksindex.BricksIndex{
		BuiltInBricks: []bricksindex.Brick{
			{
				ID:           "arduino:ai-brick",
				Name:         "AI brick with a default model",
				RequireModel: true,
				ModelName:    "installed-default-model",
			},
			{
				ID:           "arduino:ai-brick-override",
				Name:         "AI brick whose model the app overrides",
				RequireModel: true,
				ModelName:    "installed-default-model",
			},
			{
				ID:           "arduino:ai-brick-builtin",
				Name:         "AI brick wired to a model the handler does not download",
				RequireModel: true,
				ModelName:    "builtin-model",
			},
			{
				ID:           "arduino:ai-brick-unknown",
				Name:         "AI brick wired to a model the index does not know",
				RequireModel: true,
				ModelName:    "unknown-model",
			},
			{
				ID:   "arduino:plain-brick",
				Name: "Brick that requires no model",
			},
		},
	}

	modelIndex := &modelsindex.ModelsIndex{
		InternalModels: []modelsindex.AIModel{
			{
				ID:         "installed-default-model",
				Status:     modelsindex.InstalledStatus,
				Deployment: &modelsindex.ModelDeployment{Handler: "a-handler"},
				Bricks:     []modelsindex.BrickConfig{{ID: "arduino:ai-brick"}},
			},
			{
				ID:         "installed-override-model",
				Status:     modelsindex.InstalledStatus,
				Deployment: &modelsindex.ModelDeployment{Handler: "a-handler"},
				Bricks:     []modelsindex.BrickConfig{{ID: "arduino:ai-brick-override"}},
			},
			{
				// A pre-loaded model is there by declaration: NeedsNoDownload short-circuits
				// its install even though it reads as not installed.
				ID:         "builtin-model",
				Status:     modelsindex.NotInstalledStatus,
				Deployment: &modelsindex.ModelDeployment{PreLoaded: true},
				Bricks:     []modelsindex.BrickConfig{{ID: "arduino:ai-brick-builtin"}},
			},
		},
	}

	appBricks := []app.Brick{
		{ID: "arduino:ai-brick"},
		{ID: "arduino:ai-brick-override", Model: "installed-override-model"},
		{ID: "arduino:ai-brick-builtin"},
		{ID: "arduino:ai-brick-unknown"},
		{ID: "arduino:plain-brick"},
	}

	var messages []string
	cb := func(m StreamMessage) {
		if m.GetType() == InfoType {
			messages = append(messages, m.GetData())
		}
	}

	err := prepareModels(t.Context(), nil, appBricks, bricksIndex, modelIndex, platform.Platform{}, cb)
	require.NoError(t, err)

	// The installed and the unresolved models are downloaded nothing about: only the
	// pre-loaded one reaches the install, which then finds it needs no download.
	assert.NotContains(t, messages, "downloading the model installed-default-model")
	assert.NotContains(t, messages, "downloading the model installed-override-model")
	assert.NotContains(t, messages, "downloading the model unknown-model")
}

func TestPrepareReleaseBricks(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	f, err := w.Create("src/acme/hello/brick_config.yaml")
	require.NoError(t, err)
	_, err = f.Write([]byte("id: acme:hello\nname: Hello\n"))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	var downloaded []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(archive.Len()))
		if r.Method == http.MethodHead {
			return
		}
		downloaded = append(downloaded, r.URL.Path)
		_, _ = w.Write(archive.Bytes())
	}))
	t.Cleanup(srv.Close)
	sum := sha256.Sum256(archive.Bytes())
	hello := func(url string) bricksindex.RemoteBrick {
		return bricksindex.RemoteBrick{ID: "acme:hello", Namespace: "acme", Releases: []bricksindex.RemoteRelease{{
			Version: semver.MustParse("1.0.0"), URL: url, Hash: hex.EncodeToString(sum[:]), Size: int64(archive.Len()),
		}}}
	}

	// The board lists another archive for the same version: the prepare never reads its index.
	live, err := json.Marshal(bricksindex.RemoteIndex{Bricks: []bricksindex.RemoteBrick{hello(srv.URL + "/live.zip")}})
	require.NoError(t, err)
	require.NoError(t, cfg.BricksIndexDir().MkdirAll())
	require.NoError(t, cfg.BricksIndexDir().Join(bricksindex.RemoteIndexFileName).WriteFile(live))

	appDir := paths.New(t.TempDir(), "release")
	require.NoError(t, appDir.Join("python").MkdirAll())
	require.NoError(t, appDir.Join("python", "main.py").WriteFile(nil))
	require.NoError(t, appDir.Join("app.yaml").WriteFile([]byte("name: Release\nbricks:\n- acme:hello:\n    version: 1.0.0\n")))
	require.NoError(t, appDir.Join(app.ReleaseManifestFileName).WriteFile([]byte("name: Release\n")))
	cacheDir := appDir.Join(".cache")
	require.NoError(t, cacheDir.MkdirAll())
	require.NoError(t, cacheDir.Join("frozen-bricks-config.yaml").WriteFile([]byte("bricks:\n  - id: acme:hello\n    name: Hello\n    version: 1.0.0\n")))
	a, err := app.Load(appDir)
	require.NoError(t, err)
	require.True(t, a.IsRelease())

	t.Run("without the frozen index, the bricks cannot be installed", func(t *testing.T) {
		err := prepareReleaseBricks(t.Context(), a, cfg, platform.Platform{}, func(StreamMessage) {})
		require.ErrorContains(t, err, "cannot read the bricks index the release froze")
		assert.Empty(t, downloaded)
	})

	require.NoError(t, bricksindex.WriteFrozenBricksIndex(cacheDir, &bricksindex.RemoteIndex{Bricks: []bricksindex.RemoteBrick{hello(srv.URL + "/frozen.zip")}}))

	t.Run("a missing brick is installed from the frozen index", func(t *testing.T) {
		require.NoError(t, prepareReleaseBricks(t.Context(), a, cfg, platform.Platform{}, func(StreamMessage) {}))
		assert.Equal(t, []string{"/frozen.zip"}, downloaded)
		assert.True(t, cfg.BricksDir().Join("acme", "hello", "1.0.0", "src", "acme", "hello", "brick_config.yaml").Exist())
	})

	t.Run("an installed brick is not downloaded again", func(t *testing.T) {
		downloaded = nil
		require.NoError(t, prepareReleaseBricks(t.Context(), a, cfg, platform.Platform{}, func(StreamMessage) {}))
		assert.Empty(t, downloaded)
	})
}
