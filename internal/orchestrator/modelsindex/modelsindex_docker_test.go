// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package modelsindex

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iter"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arduino/go-paths-helper"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// fakeDockerClient intercepts ContainerCreate/Wait/Attach/Start.
// All other client.APIClient methods panic — they must not be called.
type fakeDockerClient struct {
	client.APIClient

	runFunc func(image string, cmd []string) (stdout string, exitCode int)
	// runFuncEnv, when set, is called instead of runFunc and also receives the
	// container's environment.
	runFuncEnv func(image string, cmd, env []string) (stdout string, exitCode int)

	mu        sync.Mutex
	idCounter int
	pending   map[string]*pendingContainer
}

type pendingContainer struct {
	image      string
	cmd        []string
	env        []string
	attachConn net.Conn
	statusCh   chan container.WaitResponse
	errCh      chan error
}

func newFakeDockerClient(runFunc func(image string, cmd []string) (stdout string, exitCode int)) *fakeDockerClient {
	return &fakeDockerClient{
		runFunc: runFunc,
		pending: make(map[string]*pendingContainer),
	}
}

func newFakeDockerClientWithEnv(runFunc func(image string, cmd, env []string) (stdout string, exitCode int)) *fakeDockerClient {
	return &fakeDockerClient{
		runFuncEnv: runFunc,
		pending:    make(map[string]*pendingContainer),
	}
}

func (f *fakeDockerClient) ContainerCreate(_ context.Context, options client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idCounter++
	id := fmt.Sprintf("fake-%d", f.idCounter)
	cfg := options.Config
	f.pending[id] = &pendingContainer{image: cfg.Image, cmd: cfg.Cmd, env: cfg.Env}
	return client.ContainerCreateResult{ID: id}, nil
}

func (f *fakeDockerClient) ContainerWait(_ context.Context, id string, _ client.ContainerWaitOptions) client.ContainerWaitResult {
	statusCh := make(chan container.WaitResponse, 1)
	errCh := make(chan error, 1)
	f.mu.Lock()
	f.pending[id].statusCh = statusCh
	f.pending[id].errCh = errCh
	f.mu.Unlock()
	return client.ContainerWaitResult{Result: statusCh, Error: errCh}
}

func (f *fakeDockerClient) ContainerAttach(_ context.Context, id string, _ client.ContainerAttachOptions) (client.ContainerAttachResult, error) {
	clientConn, serverConn := net.Pipe()
	f.mu.Lock()
	f.pending[id].attachConn = serverConn
	f.mu.Unlock()
	return client.ContainerAttachResult{HijackedResponse: client.HijackedResponse{
		Conn:   clientConn,
		Reader: bufio.NewReader(clientConn),
	}}, nil
}

func (f *fakeDockerClient) ContainerStart(_ context.Context, id string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
	f.mu.Lock()
	p := f.pending[id]
	delete(f.pending, id)
	f.mu.Unlock()

	go func() {
		var stdout string
		var exitCode int
		if f.runFuncEnv != nil {
			stdout, exitCode = f.runFuncEnv(p.image, p.cmd, p.env)
		} else {
			stdout, exitCode = f.runFunc(p.image, p.cmd)
		}
		if stdout != "" {
			writeStdoutFrame(p.attachConn, stdout)
		}
		p.attachConn.Close()
		p.statusCh <- container.WaitResponse{StatusCode: int64(exitCode)}
	}()
	return client.ContainerStartResult{}, nil
}

func (f *fakeDockerClient) ContainerRemove(_ context.Context, _ string, _ client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	return client.ContainerRemoveResult{}, nil
}

func (f *fakeDockerClient) ImagePull(_ context.Context, _ string, _ client.ImagePullOptions) (client.ImagePullResponse, error) {
	return fakePullResponse{ReadCloser: io.NopCloser(strings.NewReader(""))}, nil
}

// fakePullResponse is what the client returns for a pull: a stream, plus the two ways
// of reading it the api offers.
type fakePullResponse struct {
	io.ReadCloser
}

func (fakePullResponse) JSONMessages(context.Context) iter.Seq2[jsonstream.Message, error] {
	return func(func(jsonstream.Message, error) bool) {}
}

func (fakePullResponse) Wait(context.Context) error { return nil }

func (f *fakeDockerClient) ImageInspect(_ context.Context, _ string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	return client.ImageInspectResult{}, nil
}

// writeStdoutFrame multiplexes the payload the way the daemon does, which is what
// stdcopy.StdCopy unframes on the other side.
func writeStdoutFrame(w io.Writer, payload string) {
	header := make([]byte, 8)
	header[0] = byte(stdcopy.Stdout)
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload))) // nolint:gosec // a test payload is small
	_, _ = w.Write(header)
	_, _ = io.WriteString(w, payload)
}

func writeModelsFile(t *testing.T, modelsDir *paths.Path, relPath, content string) {
	t.Helper()
	file := filepath.Join(modelsDir.String(), filepath.FromSlash(relPath))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
}

func TestGetModelByID_WithDockerMock(t *testing.T) {
	loadHandlersTestIndex := func(t *testing.T, dockerCli client.APIClient, modelsDir *paths.Path) *ModelsIndex {
		t.Helper()
		dir := paths.New("testdata/with-handlers")
		customModelsDir := dir.Join("custom-models")
		idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, customModelsDir, dockerCli, config.Configuration{})
		require.NoError(t, err)
		return idx
	}

	t.Run("the custom modeldir volume is not resolved at load time", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			return "", 0
		})
		idx := loadHandlersTestIndex(t, cli, paths.New(t.TempDir()))

		require.Equal(t, []string{"${MODELS_PATH}:/models"}, idx.Handlers.listing.Volumes)
		h, ok := idx.Handlers.GetHandlerByID("ai-hub-handler")
		require.True(t, ok)
		require.Equal(t, []string{"${MODELS_PATH:-/var/lib/arduino-app-cli/models}:/models"}, h.Volumes)

	})

	t.Run("piper-tts-en is pre-loaded: returns size from metadata, no Docker call", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			t.Fatal("unexpected Docker call for pre-loaded model")
			return "", 0
		})
		idx := loadHandlersTestIndex(t, cli, paths.New(t.TempDir()))

		model, err := idx.NewLookup().ByID(t.Context(), "piper-tts-en")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, uint64(46*1024*1024), model.Size)
	})

	t.Run("ei:efficientnet-b4 not installed: the listing reports it absent", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		idx := loadHandlersTestIndex(t, cli, paths.New(t.TempDir()))

		model, err := idx.NewLookup().ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, NotInstalledStatus, model.Status)
		assert.Equal(t, uint64(89*1024*1024), model.Size)
	})

	t.Run("ei:efficientnet-b4 installed: size falls back to the declared one", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		modelsDir := paths.New(t.TempDir())
		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn", "")
		idx := loadHandlersTestIndex(t, cli, modelsDir)

		model, err := idx.NewLookup().ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, InstalledStatus, model.Status)
		assert.Equal(t, uint64(89*1024*1024), model.Size)
	})

	t.Run("malformed metadata is ignored: no error and not installed", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		modelsDir := paths.New(t.TempDir())
		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/.arduino_metadata.yaml", "models: [not-valid")
		idx := loadHandlersTestIndex(t, cli, modelsDir)

		model, err := idx.NewLookup().ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, NotInstalledStatus, model.Status)
	})

	t.Run("an id nothing declares is absent, not an error", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		idx := loadHandlersTestIndex(t, cli, paths.New(t.TempDir()))

		model, err := idx.NewLookup().ByID(t.Context(), "no-such-model-id")
		require.NoError(t, err)
		assert.Nil(t, model)
	})

	t.Run("ei-model-990187-1 custom model: always installed, no Docker call", func(t *testing.T) {
		cli := newFakeDockerClient(func(image string, cmd []string) (string, int) {
			t.Fatal("unexpected Docker call for custom model")
			return "", 0
		})
		idx := loadHandlersTestIndex(t, cli, paths.New(t.TempDir()))

		model, err := idx.NewLookup().ByID(t.Context(), "ei-model-990187-1")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, InstalledStatus, model.Status)
	})
}

// TestGetModelsMergesTheListing covers what the listing adds to a model the index knows:
// the transfer in flight, and the link the record kept.
func TestGetModelsMergesTheListing(t *testing.T) {
	t.Run("a transfer in flight is its own status", func(t *testing.T) {
		cli := newFakeDockerClient(func(_ string, _ []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		modelsDir := paths.New(t.TempDir())
		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/.download", `{"status":"downloading"}`)

		dir := paths.New("testdata/with-handlers")
		idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, dir.Join("custom-models"), cli, config.Configuration{})
		require.NoError(t, err)

		models, err := idx.NewLookup().All(t.Context())
		require.NoError(t, err)
		byID := func(id string) *AIModel {
			t.Helper()
			for i := range models {
				if models[i].ID == id {
					return &models[i]
				}
			}
			t.Fatalf("model %q missing from the index", id)
			return nil
		}

		downloading := byID("ei:efficientnet-b4")
		assert.Equal(t, DownloadingStatus, downloading.Status, "a transfer in flight is its own status")

		// The field is absent for this entry: it must not inherit the neighbor's.
		installed := byID("piper-tts-en")
		assert.Equal(t, InstalledStatus, installed.Status)
	})

	t.Run("the record carries the link a model was downloaded from", func(t *testing.T) {
		cli := newFakeDockerClient(func(_ string, _ []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		modelsDir := paths.New(t.TempDir())
		modelURL := "https://huggingface.co/ggml-org/SmolVLM-256M-Instruct-GGUF/resolve/main/SmolVLM-256M-Instruct-Q8_0.gguf"
		writeModelsFile(t, modelsDir, "llamacpp/ggml-org/SmolVLM-256M-Instruct-GGUF/SmolVLM-256M-Instruct-Q8_0.gguf", "gguf")
		writeModelsFile(t, modelsDir, "llamacpp/ggml-org/SmolVLM-256M-Instruct-GGUF/mmproj-SmolVLM-256M-Instruct-Q8_0.gguf", "projector")
		writeModelsFile(t, modelsDir, "llamacpp/ggml-org/SmolVLM-256M-Instruct-GGUF/.arduino_metadata.yaml", `models:
  - handler: hf-handler
    model_id: llamacpp:ggml-org/SmolVLM-256M-Instruct-GGUF/SmolVLM-256M-Instruct-Q8_0
    model_origin: user
    files: [SmolVLM-256M-Instruct-Q8_0.gguf]
    inputs:
      models_repository: llamacpp
      model_directory: ggml-org/SmolVLM-256M-Instruct-GGUF
      model_url: `+modelURL+`
  - handler: hf-handler
    model_id: llamacpp:ggml-org/SmolVLM-256M-Instruct-GGUF/SmolVLM-256M-Instruct-Q8_0-multimodal
    model_origin: user
    files: [SmolVLM-256M-Instruct-Q8_0.gguf, mmproj-SmolVLM-256M-Instruct-Q8_0.gguf]
    inputs:
      models_repository: llamacpp
      model_directory: ggml-org/SmolVLM-256M-Instruct-GGUF
      model_url: `+modelURL+`
`)
		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/model.eim", "model")
		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/.arduino_metadata.yaml", `models:
  - handler: ei-handler
    model_id: ei:efficientnet-b4
    model_origin: built_in
    files: [model.eim]
    inputs:
      ei_project_id: "948887"
      ei_impulse_id: "4"
`)

		dir := paths.New("testdata/with-handlers")
		idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, dir.Join("custom-models"), cli, config.Configuration{})
		require.NoError(t, err)

		models, err := idx.NewLookup().All(t.Context())
		require.NoError(t, err)
		byID := func(id string) *AIModel {
			t.Helper()
			for i := range models {
				if models[i].ID == id {
					return &models[i]
				}
			}
			t.Fatalf("model %q missing from the index", id)
			return nil
		}

		// The listing reports a projection file, so the bricks that read images can run it.
		// Nothing declares this model, so its bricks are derived from what was downloaded.
		vision := byID("llamacpp:ggml-org/SmolVLM-256M-Instruct-GGUF/SmolVLM-256M-Instruct-Q8_0-multimodal")
		assert.Equal(t, []BrickConfig{{ID: vlmBrickID}, {ID: multimodalLLMBrickID}, {ID: decisionModelBrickID}}, vision.Bricks)
		assert.Equal(t, map[string]string{
			"source-model-url": modelURL,
			"runtime":          "llamacpp",
			"publisher":        "ggml-org",
		}, vision.Metadata, "the link comes from the record the listing carries")

		// This record names project and impulse numbers, not a link, so no link is added.
		assert.Equal(t, map[string]string{
			"model_size_mb": "89",
			"source":        "edgeimpulse",
			"runtime":       "edge-impulse-sdk",
			"publisher":     "edge-impulse",
		}, byID("ei:efficientnet-b4").Metadata)

		known, ok := idx.NewLookup().known("ei:efficientnet-b4")
		require.True(t, ok)
		assert.Equal(t, map[string]string{"model_size_mb": "89", "source": "edgeimpulse"}, known.Metadata,
			"the index's own entry stays as declared")
	})
}

// TestModelForBrick covers the write path: the lookup answers on plain ids, and reports
// the model under its own id so the caller stores that.
func TestModelForBrick(t *testing.T) {
	cli := newFakeDockerClient(func(_ string, _ []string) (string, int) {
		t.Fatal("unexpected Docker call for listing")
		return "", 0
	})
	modelsDir := paths.New(t.TempDir())
	writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/model.eim", "model")
	dir := paths.New("testdata/with-handlers")
	idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, dir.Join("custom-models"), cli, config.Configuration{})
	require.NoError(t, err)

	model, err := idx.NewLookup().ModelForBrick(t.Context(), "ei:efficientnet-b4", "arduino:image_classification")
	require.NoError(t, err)
	require.NotNil(t, model)
	assert.Equal(t, "ei:efficientnet-b4", model.ID)

	// A brick the model does not serve is not a lookup failure, it is simply no match.
	other, err := idx.NewLookup().ModelForBrick(t.Context(), "ei:efficientnet-b4", "arduino:tts")
	require.NoError(t, err)
	assert.Nil(t, other)
}

func TestLookupReadsTheDiskOnce(t *testing.T) {
	newIndex := func(t *testing.T, modelsDir *paths.Path) *ModelsIndex {
		t.Helper()
		cli := newFakeDockerClient(func(_ string, _ []string) (string, int) {
			t.Fatal("unexpected Docker call for listing")
			return "", 0
		})
		dir := paths.New("testdata/with-handlers")
		idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, dir.Join("custom-models"), cli, config.Configuration{})
		require.NoError(t, err)
		return idx
	}

	t.Run("three queries share one listing", func(t *testing.T) {
		modelsDir := paths.New(t.TempDir())
		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/model.eim", "model")
		lookup := newIndex(t, modelsDir).NewLookup()

		model, err := lookup.ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, InstalledStatus, model.Status)

		models, err := lookup.ByBrick(t.Context(), "arduino:image_classification")
		require.NoError(t, err)
		assert.NotEmpty(t, models)

		supported, err := lookup.ModelForBrick(t.Context(), "ei:efficientnet-b4", "arduino:image_classification")
		require.NoError(t, err)
		assert.NotNil(t, supported)
	})

	t.Run("a declared model needs no listing at all", func(t *testing.T) {
		idx := newIndex(t, paths.New(t.TempDir()))
		lookup := idx.NewLookup()

		model, err := lookup.ByID(t.Context(), "piper-tts-en")
		require.NoError(t, err)
		require.NotNil(t, model)

		supported, err := lookup.ModelForBrick(t.Context(), "piper-tts-en", "arduino:tts")
		require.NoError(t, err)
		assert.NotNil(t, supported)
	})

	t.Run("each new Lookup reads the filesystem again", func(t *testing.T) {
		modelsDir := paths.New(t.TempDir())
		idx := newIndex(t, modelsDir)
		lookup := idx.NewLookup()

		model, err := lookup.ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, NotInstalledStatus, model.Status)

		writeModelsFile(t, modelsDir, "edge-impulse/efficientnet-b4-qnn/model.eim", "model")

		model, err = lookup.ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, NotInstalledStatus, model.Status, "the lookup reuses its listing")

		model, err = idx.NewLookup().ByID(t.Context(), "ei:efficientnet-b4")
		require.NoError(t, err)
		require.NotNil(t, model)
		assert.Equal(t, InstalledStatus, model.Status, "a new lookup sees the new files")
	})
}

// TestDownloadByURL pins what reaches the container for an undeclared model: the
// hf-handler's script, the caller's URL, and models_repository fixed to llamacpp.
func TestDownloadByURL(t *testing.T) {
	var gotCmd []string
	var gotEnv []string
	cli := newFakeDockerClientWithEnv(func(_ string, cmd, env []string) (string, int) {
		if len(cmd) > 0 && strings.Contains(cmd[0], "hf_model_downloader.sh") {
			gotCmd, gotEnv = cmd, env
		}
		return `{"event":"info","description":"Downloaded to: /models/org/repo","artifacts":["/models/org/repo/m-Q4_0.gguf"],"model_id":"llamacpp:org/repo/m-Q4_0","size_mb":1}` + "\n", 0
	})
	modelsDir := paths.New(t.TempDir())
	writeModelsFile(t, modelsDir, "llamacpp/org/repo/m-Q4_0.gguf", strings.Repeat("a", 1024*1024))
	writeModelsFile(t, modelsDir, "llamacpp/org/repo/.arduino_metadata.yaml", `models:
  - handler: hf-handler
    model_id: llamacpp:org/repo/m-Q4_0
    model_origin: user
    files: [m-Q4_0.gguf]
    inputs:
      models_repository: llamacpp
      model_url: llamacpp:org/repo:Q4_0
`)
	dir := paths.New("testdata/with-handlers")
	idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, dir.Join("custom-models"), cli, config.Configuration{})
	require.NoError(t, err)

	installed, err := idx.DownloadByURL(t.Context(), cli, "llamacpp:org/repo:Q4_0", "", platform.Platform{BoardName: "ventunoq"}, func(StreamMessage) {})
	require.NoError(t, err)

	require.NotEmpty(t, gotCmd, "the hf-handler download action must run")
	assert.Contains(t, gotEnv, "model_url=llamacpp:org/repo:Q4_0")
	assert.Contains(t, gotEnv, "models_repository=llamacpp")
	assert.NotContains(t, strings.Join(gotEnv, " "), "model_mmproj_url", "an empty mmproj url must not be passed")

	// The answer is the listed model, so the caller reports what a later GetModels reports.
	assert.Equal(t, "llamacpp:org/repo/m-Q4_0", installed.ID)
	assert.Equal(t, InstalledStatus, installed.Status)
	assert.Equal(t, uint64(1024*1024), installed.Size)
	assert.Equal(t, map[string]string{
		"source-model-url": "llamacpp:org/repo:Q4_0",
		"runtime":          "llamacpp",
		"publisher":        "org",
	}, installed.Metadata)
}

// A repository already on disk is not transferred again: the handler reports the model it
// finds, with no "complete" event, and the route answers from that event alone.
func TestDownloadByURLReportsAnInstalledModel(t *testing.T) {
	cli := newFakeDockerClient(func(_ string, cmd []string) (string, int) {
		return `{"event":"info","description":"Model exists: org/repo (m-Q4_0.gguf)","artifacts":["/models/org/repo/m-Q4_0.gguf"],"model_id":"llamacpp:org/repo/m-Q4_0","size_mb":1}` + "\n", 0
	})
	modelsDir := paths.New(t.TempDir())
	writeModelsFile(t, modelsDir, "llamacpp/org/repo/m-Q4_0.gguf", strings.Repeat("a", 1024*1024))
	writeModelsFile(t, modelsDir, "llamacpp/org/repo/.arduino_metadata.yaml", `models:
  - handler: hf-handler
    model_id: llamacpp:org/repo/m-Q4_0
    model_origin: user
    files: [m-Q4_0.gguf]
    inputs:
      models_repository: llamacpp
      model_url: llamacpp:org/repo:Q4_0
`)
	dir := paths.New("testdata/with-handlers")
	idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, modelsDir, dir.Join("custom-models"), cli, config.Configuration{})
	require.NoError(t, err)

	var messages []string
	installed, err := idx.DownloadByURL(t.Context(), cli, "llamacpp:org/repo:Q4_0", "", platform.Platform{BoardName: "ventunoq"}, func(e StreamMessage) {
		if e.IsData() {
			messages = append(messages, e.GetData())
		}
	})
	require.NoError(t, err)

	assert.Equal(t, "llamacpp:org/repo/m-Q4_0", installed.ID)
	assert.Equal(t, uint64(1024*1024), installed.Size, "the size is the one on disk, not a transfer total")
	assert.Equal(t, []string{"Model exists: org/repo (m-Q4_0.gguf)"}, messages)
}

// A model installed by its declaration reaches no container. The install route answers it
// without calling Download at all, so this guards the other callers.
func TestDownloadRefusesAModelWithNothingToDownload(t *testing.T) {
	var started int
	cli := newFakeDockerClient(func(_ string, _ []string) (string, int) {
		started++
		return "", 0
	})
	dir := paths.New("testdata/with-handlers")
	idx, err := Load(platform.Platform{BoardName: "ventunoq"}, dir, paths.New("not-existing-path"), dir.Join("custom-models"), cli, config.Configuration{})
	require.NoError(t, err)

	// A nil docker client: a model that needs no download must not read it.
	installed, err := idx.Install(t.Context(), nil, "piper-tts-en", platform.Platform{BoardName: "ventunoq"}, func(StreamMessage) {})

	require.NoError(t, err)
	assert.Equal(t, InstalledStatus, installed.Status, "a pre-loaded model is installed already")
	assert.Zero(t, started, "a pre-loaded model must not start the downloader")

	// The guard stays on the runner, for a caller that reaches it with such a model.
	preLoaded, ok := idx.known("piper-tts-en")
	require.True(t, ok)
	_, err = idx.runDownload(t.Context(), cli, *preLoaded, platform.Platform{BoardName: "ventunoq"}, func(StreamMessage) {})
	require.ErrorIs(t, err, ErrNoHandler)
}
