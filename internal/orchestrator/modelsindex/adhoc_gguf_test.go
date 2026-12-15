// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package modelsindex

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

func newModelsIndexWithFiles(t testing.TB, modelsList string, files map[string]string) *ModelsIndex {
	t.Helper()
	assetsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "models-list.yaml"), []byte(modelsList), 0o600))
	handlers, err := os.ReadFile("testdata/with-handlers/models-handlers.yaml")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(assetsDir, "models-handlers.yaml"), handlers, 0o600))
	modelsDir := t.TempDir()
	for name, content := range files {
		fullPath := filepath.Join(modelsDir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o755))
		require.NoError(t, os.WriteFile(fullPath, []byte(content), 0o600))
	}
	idx, err := Load(platform.Platform{BoardName: "unoq"}, paths.New(assetsDir), paths.New(modelsDir), nil, nil, config.Configuration{})
	require.NoError(t, err)
	return idx
}

func modelIDAndName(models []AIModelLite) [][2]string {
	res := make([][2]string, len(models))
	for i, model := range models {
		res[i] = [2]string{model.ID, model.Name}
	}
	return res
}

// Expected IDs and names come from the list_models.py and host filtering behavior at
// app-bricks-py bricks/0.14.0.
func TestModelsForBrickDiscoversAdHocGGUFModels(t *testing.T) {
	t.Run("records qualify each quantization and a projector adds a multimodal model", func(t *testing.T) {
		idx := newModelsIndexWithFiles(t, "models: []\n", map[string]string{
			"llamacpp/org/repo/model-Q4.gguf":   "gguf",
			"llamacpp/org/repo/model-Q8.gguf":   "gguf",
			"llamacpp/org/repo/mmproj-F16.gguf": "projector",
			"llamacpp/org/repo/.arduino_metadata.yaml": `models:
  - model_id: llamacpp:org/repo/model-Q4
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q4.gguf}
    files: [model-Q4.gguf]
  - model_id: llamacpp:org/repo/model-Q4-multimodal
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q4.gguf}
    files: [model-Q4.gguf, mmproj-F16.gguf]
  - model_id: llamacpp:org/repo/model-Q8
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q8.gguf}
    files: [model-Q8.gguf]
  - model_id: llamacpp:org/repo/model-Q8-multimodal
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q8.gguf}
    files: [model-Q8.gguf, mmproj-F16.gguf]
`,
		})

		require.Equal(t, [][2]string{
			{"llamacpp:org/repo/model-Q4", "org/repo/model-Q4"},
			{"llamacpp:org/repo/model-Q8", "org/repo/model-Q8"},
		}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
		require.Equal(t, [][2]string{
			{"llamacpp:org/repo/model-Q4-multimodal", "org/repo/model-Q4-multimodal"},
			{"llamacpp:org/repo/model-Q8-multimodal", "org/repo/model-Q8-multimodal"},
		}, modelIDAndName(idx.ModelsForBrick(vlmBrickID)))
		require.Equal(t, []string{
			"llamacpp:org/repo/model-Q4",
			"llamacpp:org/repo/model-Q4-multimodal",
			"llamacpp:org/repo/model-Q8",
			"llamacpp:org/repo/model-Q8-multimodal",
		}, slicesOfIDs(idx.ModelsForBrick(decisionModelBrickID)))
	})

	t.Run("an unrecorded file is not exposed as a compatible model", func(t *testing.T) {
		idx := newModelsIndexWithFiles(t, `models:
  - llamacpp:plain:
      name: Declared Plain
      deployment:
        pre-loaded: true
      bricks:
        - id: arduino:llm
`, map[string]string{
			"llamacpp/org/repo/plain.gguf": "gguf",
		})

		require.Equal(t, [][2]string{
			{"llamacpp:plain", "Declared Plain"},
		}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
	})

	t.Run("a malformed record does not hide valid records in the same file", func(t *testing.T) {
		idx := newModelsIndexWithFiles(t, "models: []\n", map[string]string{
			"llamacpp/org/repo/model.gguf": "gguf",
			"llamacpp/org/repo/.arduino_metadata.yaml": `models:
  - not-a-record
  - model_id: llamacpp:org/repo/model
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model.gguf}
    files: [model.gguf]
  - 42
`,
		})

		require.Equal(t, [][2]string{
			{"llamacpp:org/repo/model", "org/repo/model"},
		}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
	})

	t.Run("a file at a declared location is not listed again", func(t *testing.T) {
		idx := newModelsIndexWithFiles(t, `models:
  - curated-model:
      name: Curated Model
      deployment:
        pre-loaded: true
        platforms:
          - unoq:
              variables:
                models_repository: llamacpp
                model_directory: org/repo
                model_url: https://huggingface.co/org/repo/resolve/main/model-Q4.gguf
      bricks:
        - id: arduino:llm
`, map[string]string{
			"llamacpp/org/repo/model-Q4.gguf": "gguf",
			"llamacpp/org/repo/.arduino_metadata.yaml": `models:
  - model_id: curated-model
    model_origin: built_in
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q4.gguf}
    files: [model-Q4.gguf]
`,
		})

		require.Equal(t, [][2]string{
			{"curated-model", "Curated Model"},
		}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
	})

	t.Run("pending download with no file takes its name from the marker", func(t *testing.T) {
		idx := newModelsIndexWithFiles(t, "models: []\n", map[string]string{
			"llamacpp/org/pending/.download": `{"model_url":"https://huggingface.co/org/pending/resolve/main/new-Q4.gguf","file_patterns":["*Q4.gguf"]}`,
			"llamacpp/org/pending/.arduino_metadata.yaml": `models:
  - model_id: llamacpp:org/pending/new-Q4
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/new-Q4.gguf}
    files: [new-Q4.gguf]
`,
		})

		require.Equal(t, [][2]string{
			{"llamacpp:org/pending/new-Q4", "org/pending/new-Q4"},
		}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
	})

	t.Run("a file downloading without a record is qualified and the marker adds no duplicate", func(t *testing.T) {
		idx := newModelsIndexWithFiles(t, "models: []\n", map[string]string{
			"llamacpp/org/repo/live-Q4.gguf": "gguf",
			"llamacpp/org/repo/.download":    `{"model_url":"https://huggingface.co/org/repo/resolve/main/live-Q4.gguf","file_patterns":["*Q4.gguf"]}`,
			"llamacpp/org/repo/.arduino_metadata.yaml": `models:
  - model_id: llamacpp:org/repo/live-Q4
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/live-Q4.gguf}
    files: [live-Q4.gguf]
`,
		})

		require.Equal(t, [][2]string{
			{"llamacpp:org/repo/live-Q4", "org/repo/live-Q4"},
		}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
	})
}

func TestGGUFNamingHelpers(t *testing.T) {
	t.Run("modelSubdir mirrors get_model_subdir", func(t *testing.T) {
		for _, tc := range []struct {
			repository string
			want       string
		}{
			{"/var/lib/arduino-app-cli/models/llamacpp", "llamacpp"},
			{"/var/lib/arduino-app-cli/models/audio-analytics/tts", "audio-analytics/tts"},
			{"models/genai", "genai"},
			{"models/audio-analytics/asr", "audio-analytics/asr"},
			{"edge-impulse", "edge-impulse"},
			{"", ""},
		} {
			require.Equal(t, tc.want, modelSubdir(tc.repository), tc.repository)
		}
	})

	t.Run("ggufBasename mirrors gguf_basename", func(t *testing.T) {
		for _, tc := range []struct {
			modelURL string
			want     string
		}{
			{"https://huggingface.co/org/repo/resolve/main/model-Q4.gguf?download=true", "model-Q4.gguf"},
			{"https://huggingface.co/org/repo/resolve/main/model-Q4.gguf/", "model-Q4.gguf"},
			{"org/repo:model-Q4_0.gguf", "model-Q4_0.gguf"},
			{"org/repo:Q4_0", ""},
			{"https://example.test/model%2FQ4.gguf", "model%2FQ4.gguf"},
			{"", ""},
		} {
			require.Equal(t, tc.want, ggufBasename(tc.modelURL), tc.modelURL)
		}
	})
}

func BenchmarkModelsForBrickAdHoc(b *testing.B) {
	idx := newModelsIndexWithFiles(b, "models: []\n", map[string]string{
		"llamacpp/org/repo/model-Q4.gguf":   "gguf",
		"llamacpp/org/repo/model-Q8.gguf":   "gguf",
		"llamacpp/org/repo/mmproj-F16.gguf": "projector",
		"llamacpp/org/repo/.arduino_metadata.yaml": `models:
  - model_id: llamacpp:org/repo/model-Q4
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q4.gguf}
    files: [model-Q4.gguf]
  - model_id: llamacpp:org/repo/model-Q8
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model-Q8.gguf}
    files: [model-Q8.gguf]
`,
	})

	b.ReportAllocs()
	for b.Loop() {
		_ = idx.ModelsForBrick(llmBrickID)
	}
}

func slicesOfIDs(models []AIModelLite) []string {
	res := make([]string, len(models))
	for i, model := range models {
		res[i] = model.ID
	}
	return res
}

func TestAdHocModelsDoNotRunTheListingContainer(t *testing.T) {
	var listingCalls atomic.Int32
	cli := newFakeDockerClient(func(string, []string) (string, int) {
		listingCalls.Add(1)
		return "", 1
	})
	modelsDir := t.TempDir()
	filePath := filepath.Join(modelsDir, "llamacpp", "org", "repo", "model.gguf")
	require.NoError(t, os.MkdirAll(filepath.Dir(filePath), 0o755))
	require.NoError(t, os.WriteFile(filePath, []byte("gguf"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(filePath), ".arduino_metadata.yaml"), []byte(`models:
  - model_id: llamacpp:org/repo/model
    model_origin: user
    handler: hf-handler
    inputs: {model_url: https://example.test/model.gguf}
    files: [model.gguf]
`), 0o600))

	idx, err := Load(platform.Platform{BoardName: "unoq"}, paths.New("testdata/with-handlers"), paths.New(modelsDir), nil, cli, config.Configuration{})
	require.NoError(t, err)

	require.Equal(t, [][2]string{
		{"llamacpp:org/repo/model", "org/repo/model"},
	}, modelIDAndName(idx.ModelsForBrick(llmBrickID)))
	require.Zero(t, listingCalls.Load())
}
