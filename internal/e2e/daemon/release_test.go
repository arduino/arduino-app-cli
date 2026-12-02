// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/e2e"
	"github.com/arduino/arduino-app-cli/internal/e2e/client"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex/custommodel"
	"github.com/arduino/arduino-app-cli/pkg/release"
)

// TestAppBuildInvalidTarget asserts the build endpoint rejects an unsupported
// board before any docker work, so it runs on every architecture.
func TestAppReleaseBuildInvalidTarget(t *testing.T) {
	httpClient := GetHttpclient(t)

	createResp, err := httpClient.CreateAppWithResponse(
		t.Context(),
		&client.CreateAppParams{SkipSketch: new(true)},
		client.CreateAppRequest{Icon: new("💻"), Name: "app-to-build"},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, createResp.StatusCode())
	appID := *createResp.JSON201.Id

	resp, err := httpClient.BuildAppWithResponse(t.Context(), appID, client.BuildAppJSONRequestBody{
		Target: new("not-a-board"),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode())

	var body models.ErrorResponse
	require.NoError(t, json.Unmarshal(resp.Body, &body))
	require.Contains(t, body.Details, "the field 'target' must be one of")
}

// TestAppReleaseBuildStream builds a release through the API and asserts the archive is
// sent back as the last part of the response while the optional build_id tags the build
// events stream. The python environment is built in the runner image, which is
// arm64 only, so a docker daemon is required as well.
func TestAppReleaseBuildStream(t *testing.T) {
	if runtime.GOARCH != ARM64Arch {
		t.Skipf("Skipping test: requires arm64 architecture, currently running on %s", runtime.GOARCH)
	}

	httpClient, daemonAddr := GetHttpclientAndAddr(t, e2e.WithBoardName("unoq"))

	const (
		appName      = "streamed-build-app"
		target       = "unoq"
		releaseLabel = "my-release-label"
		buildID      = "build-42"
	)

	createResp, err := httpClient.CreateAppWithResponse(
		t.Context(),
		&client.CreateAppParams{SkipSketch: new(true)},
		client.CreateAppRequest{Icon: new("💻"), Name: appName},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, createResp.StatusCode())
	appID := *createResp.JSON201.Id

	// The runner image is pulled before the venv is built, so a build is not quick.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()

	// Subscribe to the build events stream before triggering the build: the broker
	// only reaches the subscribers present when an event is published.
	eventsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, daemonAddr+"/v1/apps/build/events", nil)
	require.NoError(t, err)
	events, err := newSSEClient(eventsReq)
	require.NoError(t, err)

	type buildOutcome struct {
		resp *client.BuildAppResp
		err  error
	}
	buildResult := make(chan buildOutcome, 1)
	go func() {
		resp, err := httpClient.BuildAppWithResponse(ctx, appID, client.BuildAppJSONRequestBody{
			Target:       new(target),
			ReleaseLabel: new(releaseLabel),
			BuildId:      new(buildID),
		})
		buildResult <- buildOutcome{resp, err}
	}()

	// The "done" event is published, tagged with the build id, before the archive is
	// streamed, so a subscriber sees the build finish on the stream it filters by id.
	var sawDone bool
	for e := range events {
		t.Log("Received SSE event", "event", e.Event, sseEventData, string(e.Data))
		switch e.Event {
		case sseEventError:
			var payload struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			// SERVER_CLOSED is emitted by the SSE teardown on every stream; ignore it.
			if payload.Code == sseCodeServerClosed {
				continue
			}
			t.Fatalf("build failed: code=%s message=%s", payload.Code, payload.Message)
		case sseEventDone:
			var payload struct {
				BuildID string `json:"build_id"`
				Name    string `json:"name"`
				Target  string `json:"target"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			assert.Equal(t, buildID, payload.BuildID, "the done event must carry the build id")
			assert.Equal(t, target, payload.Target)
			sawDone = true
		}
		if sawDone {
			break
		}
	}
	require.True(t, sawDone, "no done event received on the build events stream")

	outcome := <-buildResult
	require.NoError(t, outcome.err)
	resp := outcome.resp
	require.Equal(t, http.StatusOK, resp.StatusCode())

	// The body is a valid gzip stream: what it ships is asserted by the cli build test.
	gzipReader, err := gzip.NewReader(bytes.NewReader(builtArchive(t, resp)))
	require.NoError(t, err)
	require.NoError(t, gzipReader.Close())
}

// builtArchive reads the release archive out of a build response: its last part.
func builtArchive(t *testing.T, resp *client.BuildAppResp) []byte {
	t.Helper()

	last, body := lastBuildPart(t, resp)
	require.Equal(t, "application/gzip", last.Header.Get("Content-Type"), "the build failed: %s", body)
	disposition := last.Header.Get("Content-Disposition")
	assert.Contains(t, disposition, "attachment")
	assert.Contains(t, disposition, release.ReleaseArchiveExt)
	return body
}

func lastBuildPart(t *testing.T, resp *client.BuildAppResp) (*multipart.Part, []byte) {
	t.Helper()

	mediaType, params, err := mime.ParseMediaType(resp.HTTPResponse.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/mixed", mediaType)

	var last *multipart.Part
	var body []byte
	reader := multipart.NewReader(bytes.NewReader(resp.Body), params["boundary"])
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		last = part
		body, err = io.ReadAll(part)
		require.NoError(t, err)
	}
	require.NotNil(t, last, "the build response has no part")
	return last, body
}

// TestAppReleaseBuildFailure asserts a build that fails once started is answered with a
// 200 whose last part is the error.
func TestAppReleaseBuildFailure(t *testing.T) {
	if runtime.GOARCH != ARM64Arch {
		t.Skipf("Skipping test: requires arm64 architecture, currently running on %s", runtime.GOARCH)
	}

	httpClient := GetHttpclient(t, e2e.WithBoardName("unoq"))

	createResp, err := httpClient.CreateAppWithResponse(
		t.Context(),
		&client.CreateAppParams{SkipSketch: new(true)},
		client.CreateAppRequest{Icon: new("💻"), Name: "failing-build-app"},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, createResp.StatusCode())
	appID := *createResp.JSON201.Id

	detailsResp, err := httpClient.GetAppDetailsWithResponse(t.Context(), appID)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, detailsResp.StatusCode())
	require.NotNil(t, detailsResp.JSON200.Path)
	requirements := paths.New(*detailsResp.JSON200.Path, "python", "requirements.txt")
	require.NoError(t, requirements.WriteFile([]byte("a-package-that-does-not-exist==9.9.9\n")))

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	resp, err := httpClient.BuildAppWithResponse(ctx, appID, client.BuildAppJSONRequestBody{Target: new("unoq")})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode())

	last, body := lastBuildPart(t, resp)
	require.Equal(t, "application/json", last.Header.Get("Content-Type"))
	var failure struct {
		Event string `json:"event"`
		models.ErrorResponse
	}
	require.NoError(t, json.Unmarshal(body, &failure))
	assert.Equal(t, "error", failure.Event)
	assert.Equal(t, "INTERNAL_SERVER_ERROR", failure.Code)
	assert.Contains(t, failure.Details, "failed to build the python environment")
}

func TestAppReleaseInstallFromArchive(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skipf("Skipping test: requires arm64 architecture, currently running on %s", runtime.GOARCH)
	}

	cli := e2e.CreateEnvForDaemon(t, e2e.WithBoardName("unoq"))
	daemonAddr := cli.DaemonAddr
	httpClient, err := client.NewClientWithResponses(daemonAddr)
	require.NoError(t, err)

	const (
		appName = "release-install-app"
		target  = "unoq"
	)

	createResp, err := httpClient.CreateAppWithResponse(
		t.Context(),
		&client.CreateAppParams{SkipSketch: new(true)},
		client.CreateAppRequest{Icon: new("💻"), Name: appName},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, createResp.StatusCode())
	appID := *createResp.JSON201.Id

	// The state the app wrote before the build, which the release must install as it is.
	detailsResp, err := httpClient.GetAppDetailsWithResponse(t.Context(), appID)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, detailsResp.StatusCode())
	require.NotNil(t, detailsResp.JSON200.Path)
	appDataDir := paths.New(*detailsResp.JSON200.Path, "data")
	require.NoError(t, appDataDir.MkdirAll())
	require.NoError(t, appDataDir.Join("keep.txt").WriteFile([]byte("state\n")))

	buildResp, err := httpClient.BuildAppWithResponse(t.Context(), appID, client.BuildAppJSONRequestBody{
		Target:      new(target),
		IncludeData: new(true),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, buildResp.StatusCode())

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", appName+".ard")
	require.NoError(t, err)
	_, err = part.Write(builtArchive(t, buildResp))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	installReq, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		daemonAddr+"/v1/apps/install?prepare=true",
		body,
	)
	require.NoError(t, err)
	installReq.Header.Set("Content-Type", writer.FormDataContentType())

	events, err := newSSEClient(installReq)
	require.NoError(t, err)

	var sawDone bool
	var releaseID string
	for e := range events {
		t.Log("Received SSE event", "event", e.Event, sseEventData, string(e.Data))
		switch e.Event {
		case sseEventError:
			var payload struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			// ignore SERVER_CLOSED
			if payload.Code == sseCodeServerClosed {
				continue
			}
			t.Fatalf("install failed: code=%s message=%s", payload.Code, payload.Message)
		case sseEventDone:
			var payload struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Release string `json:"release"`
				Target  string `json:"target"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			assert.Equal(t, appName, payload.Name)
			assert.Equal(t, target, payload.Target)
			assert.NotEmpty(t, payload.ID)
			assert.NotEmpty(t, payload.Release)
			releaseID = payload.ID
			sawDone = true
		}
		if sawDone {
			break
		}
	}
	require.True(t, sawDone, "no done event received on the install stream")

	t.Run("the data the release ships is installed", func(t *testing.T) {
		detailsResp, err := httpClient.GetAppDetailsWithResponse(t.Context(), releaseID)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, detailsResp.StatusCode())
		require.NotNil(t, detailsResp.JSON200.Path)

		content, err := paths.New(*detailsResp.JSON200.Path, "data", "keep.txt").ReadFile()
		require.NoError(t, err)
		assert.Equal(t, "state\n", string(content))
	})

	t.Run("a restart stops and starts the release", func(t *testing.T) {
		detailsResp, err := httpClient.GetAppDetailsWithResponse(t.Context(), releaseID)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, detailsResp.StatusCode())
		require.NotNil(t, detailsResp.JSON200.Path)
		releaseDir := paths.New(*detailsResp.JSON200.Path)

		startApp(t, httpClient, releaseID)
		before := mainContainer(t, releaseDir)
		stdout := restartApp(t, httpClient, releaseID, false)
		require.Contains(t, stdout, "Stopping app")
		require.NotContains(t, stdout, "Reloading the app in its container")
		require.NotEqual(t, before, mainContainer(t, releaseDir))
	})

	t.Run("clone into an editable app", func(t *testing.T) {
		cloneResp, err := httpClient.CloneAppWithResponse(t.Context(), releaseID, client.CloneRequest{Name: new("cloned-from-release")})
		require.NoError(t, err)
		require.Equal(t, http.StatusCreated, cloneResp.StatusCode())
		require.NotNil(t, cloneResp.JSON201.Id)

		detailsResp, err := httpClient.GetAppDetailsWithResponse(t.Context(), *cloneResp.JSON201.Id)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, detailsResp.StatusCode())
		details := detailsResp.JSON200
		assert.Equal(t, "cloned-from-release", details.Name)
		assert.False(t, details.Release != nil && *details.Release, "the clone of a release must not be a release")
		require.NotNil(t, details.Path)
		assert.FileExists(t, filepath.Join(*details.Path, "app.yaml"))
		assert.FileExists(t, filepath.Join(*details.Path, "README.md"))
		assert.FileExists(t, filepath.Join(*details.Path, "python", "main.py"))
		assert.NoFileExists(t, filepath.Join(*details.Path, "release.yaml"))
		assert.NoDirExists(t, filepath.Join(*details.Path, ".cache"))
		assert.NoDirExists(t, filepath.Join(*details.Path, "data"))
	})
}

// TestAppReleasePrepare installs a release without letting install prepare it, then
// asserts the prepare endpoint downloads what it needs on its own.
func TestAppReleasePrepare(t *testing.T) {
	if runtime.GOARCH != ARM64Arch {
		t.Skipf("Skipping test: requires arm64 architecture, currently running on %s", runtime.GOARCH)
	}

	// The only downloadable models of the test assets are for ventunoq.
	httpClient, daemonAddr := GetHttpclientAndAddr(t, e2e.WithModelsDir(e2e.MkTempDir(t, "models")), e2e.WithBoardName("ventunoq"))

	const (
		appName = "release-prepare-app"
		target  = "ventunoq"
		modelID = "ei:desk-items-detector"
	)

	createResp, err := httpClient.CreateAppWithResponse(
		t.Context(),
		&client.CreateAppParams{SkipSketch: new(true)},
		client.CreateAppRequest{Icon: new("💻"), Name: appName},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, createResp.StatusCode())
	appID := *createResp.JSON201.Id

	brickResp, err := httpClient.UpsertAppBrickInstanceWithResponse(
		t.Context(), appID, "arduino:object_detection",
		client.BrickCreateUpdateRequest{Model: new(models.EncodeModelID(modelID))},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, brickResp.StatusCode())

	buildResp, err := httpClient.BuildAppWithResponse(t.Context(), appID, client.BuildAppJSONRequestBody{
		Target: new(target),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, buildResp.StatusCode())

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", appName+".ard")
	require.NoError(t, err)
	_, err = part.Write(builtArchive(t, buildResp))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	installReq, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		daemonAddr+"/v1/apps/install",
		body,
	)
	require.NoError(t, err)
	installReq.Header.Set("Content-Type", writer.FormDataContentType())

	installEvents, err := newSSEClient(installReq)
	require.NoError(t, err)

	var installedID string
	var sawInstallDone bool
	for e := range installEvents {
		t.Log("Received SSE event", "event", e.Event, sseEventData, string(e.Data))
		switch e.Event {
		case sseEventError:
			var payload struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			if payload.Code == sseCodeServerClosed {
				continue
			}
			t.Fatalf("install failed: code=%s message=%s", payload.Code, payload.Message)
		case sseEventDone:
			var payload struct {
				ID string `json:"id"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			installedID = payload.ID
			sawInstallDone = true
		}
		if sawInstallDone {
			break
		}
	}
	require.True(t, sawInstallDone, "no done event received on the install stream")
	require.NotEmpty(t, installedID)

	prepareReq, err := http.NewRequestWithContext(
		t.Context(),
		http.MethodPut,
		daemonAddr+"/v1/apps/"+installedID+"/prepare",
		nil,
	)
	require.NoError(t, err)

	prepareEvents, err := newSSEClient(prepareReq)
	require.NoError(t, err)

	var sawPrepareDone bool
	for e := range prepareEvents {
		t.Log("Received SSE event", "event", e.Event, sseEventData, string(e.Data))
		switch e.Event {
		case sseEventError:
			var payload struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			if payload.Code == sseCodeServerClosed {
				continue
			}
			t.Fatalf("prepare failed: code=%s message=%s", payload.Code, payload.Message)
		case sseEventDone:
			var payload struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Release string `json:"release"`
				Target  string `json:"target"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			assert.Equal(t, installedID, payload.ID)
			assert.Equal(t, appName, payload.Name)
			assert.Equal(t, target, payload.Target)
			assert.NotEmpty(t, payload.Release)
			sawPrepareDone = true
		}
		if sawPrepareDone {
			break
		}
	}
	require.True(t, sawPrepareDone, "no done event received on the prepare stream")

	modelResp, err := httpClient.GetAIModelDetailsWithResponse(t.Context(), models.EncodeModelID(modelID))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, modelResp.StatusCode())
	require.NotNil(t, modelResp.JSON200)
	assert.Equal(t, client.ModelStatus("installed"), *modelResp.JSON200.Status, "prepare must download the model of the release")
}

// TestAppReleaseEIModel builds a release of an app wired with an Edge Impulse model of a
// user project, and installs it on a board that does not hold that model: it is on no
// index, so the archive is what has to carry it. TestAppReleaseInstallFromArchive
// installs an app with no brick and no model, so neither half is covered there.
func TestAppReleaseEIModel(t *testing.T) {
	if runtime.GOARCH != ARM64Arch {
		t.Skipf("Skipping test: requires arm64 architecture, currently running on %s", runtime.GOARCH)
	}

	customModelDir := e2e.MkTempDir(t, "custom-models")
	httpClient, daemonAddr := GetHttpclientAndAddr(t, e2e.WithCustomModelDir(customModelDir), e2e.WithBoardName("unoq"))

	const (
		appName = "release-ei-model-app"
		target  = "unoq"
		brickID = "arduino:audio_classification"
		modelID = "ei-model-42-7"
	)
	// The deploy of a user project leaves the model on the board, and nowhere else.
	modelDir := customModelDir.Join("custom-ei", modelID)
	modelContent := []byte("the impulse of the user\n")
	_, err := custommodel.Store(modelDir, custommodel.ModelDescriptor{
		ID:     modelID,
		Name:   "the impulse of the user",
		Runner: "brick",
		Bricks: []custommodel.BrickConfig{{
			ID: brickID,
			ModelConfiguration: map[string]string{
				"CUSTOM_MODEL_PATH":             modelDir.String(),
				"EI_AUDIO_CLASSIFICATION_MODEL": modelDir.Join("model.eim").String(),
			},
		}},
		Metadata: map[string]string{
			"source":                "edgeimpulse",
			"ei-project-id":         "42",
			"ei-impulse-id":         "7",
			"ei-impulse-name":       "my impulse",
			"ei-deployment-version": "3",
			"ei-model-type":         "float32",
			"ei-engine":             "tflite",
		},
	}, io.NopCloser(bytes.NewReader(modelContent)), "model.eim")
	require.NoError(t, err, "failed to store the model in the custom model directory")

	createResp, err := httpClient.CreateAppWithResponse(
		t.Context(),
		&client.CreateAppParams{SkipSketch: new(true)},
		client.CreateAppRequest{Icon: new("💻"), Name: appName},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusCreated, createResp.StatusCode())
	appID := *createResp.JSON201.Id

	brickResp, err := httpClient.UpsertAppBrickInstanceWithResponse(
		t.Context(), appID, brickID,
		client.BrickCreateUpdateRequest{Model: new(models.EncodeModelID(modelID))},
	)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, brickResp.StatusCode())

	buildResp, err := httpClient.BuildAppWithResponse(t.Context(), appID, client.BuildAppJSONRequestBody{
		Target: new(target),
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, buildResp.StatusCode())

	// The board of the install is one the model was never deployed to.
	require.NoError(t, modelDir.RemoveAll())

	// Not prepared: what the release needs to run is the containers of the brick, and
	// the model is not one of them.
	installed := installRelease(t, daemonAddr, appName+release.ReleaseArchiveExt, builtArchive(t, buildResp), false)
	require.NotEmpty(t, installed.ID)

	// The app folder keeps no copy of what was installed for the board.
	detailsResp, err := httpClient.GetAppDetailsWithResponse(t.Context(), installed.ID)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, detailsResp.StatusCode())
	assert.NoDirExists(t, filepath.Join(*detailsResp.JSON200.Path, "custom-ei"))

	// The model is back where the frozen compose binds it from.
	content, err := modelDir.Join("model.eim").ReadFile()
	require.NoError(t, err)
	assert.Equal(t, modelContent, content)
	assert.FileExists(t, modelDir.Join("model.yaml").String())

	// And the board lists it as its own, as it does for a model deployed on it.
	modelsResp, err := httpClient.GetAIModelsWithResponse(t.Context(), nil)
	require.NoError(t, err)
	require.NotNil(t, modelsResp.JSON200)
	ids := make([]string, 0, len(*modelsResp.JSON200.Models))
	for _, model := range *modelsResp.JSON200.Models {
		ids = append(ids, *model.IdDecoded)
	}
	assert.Contains(t, ids, modelID)
}

// installReleaseDone is the payload of the done event the install stream ends with.
type installReleaseDone struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Release string `json:"release"`
	Target  string `json:"target"`
}

// installRelease uploads an archive to the install endpoint and answers with the done
// event of its stream. prepare asks the install to download what the release needs.
func installRelease(t *testing.T, daemonAddr, fileName string, archive []byte, prepare bool) installReleaseDone {
	t.Helper()

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", fileName)
	require.NoError(t, err)
	_, err = part.Write(archive)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	url := daemonAddr + "/v1/apps/install"
	if prepare {
		url += "?prepare=true"
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, url, body)
	require.NoError(t, err)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	events, err := newSSEClient(req)
	require.NoError(t, err)

	var done installReleaseDone
	var sawDone bool
	for e := range events {
		t.Log("Received SSE event", "event", e.Event, sseEventData, string(e.Data))
		switch e.Event {
		case sseEventError:
			var payload struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(e.Data, &payload))
			// SERVER_CLOSED is emitted by the SSE teardown on every stream; ignore it.
			if payload.Code == sseCodeServerClosed {
				continue
			}
			t.Fatalf("install failed: code=%s message=%s", payload.Code, payload.Message)
		case sseEventDone:
			require.NoError(t, json.Unmarshal(e.Data, &done))
			sawDone = true
		}
		if sawDone {
			break
		}
	}
	require.True(t, sawDone, "no done event received on the install stream")
	return done
}
