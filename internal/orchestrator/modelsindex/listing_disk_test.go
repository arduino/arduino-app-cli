// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package modelsindex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetModelSubdirAndModelDirectory(t *testing.T) {
	tests := []struct {
		name       string
		repository string
		wantSubdir string
	}{
		{name: "last /models/ segment", repository: "/var/models/ai-hub/models/edge-impulse", wantSubdir: "edge-impulse"},
		{name: "models prefix", repository: "models/llamacpp", wantSubdir: "llamacpp"},
		{name: "plain repository", repository: "ai-hub", wantSubdir: "ai-hub"},
		{name: "empty", repository: "", wantSubdir: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantSubdir, getModelSubdir(tt.repository))
		})
	}

	variablesTests := []struct {
		name      string
		variables map[string]string
		want      string
	}{
		{name: "explicit directory wins", variables: map[string]string{"model_directory": "explicit", "model_name": "model.gguf"}, want: "explicit"},
		{name: "derived directory", variables: map[string]string{"model_name": "m", "model_type": "t", "quantization": "q", "chipset": "c"}, want: "m-t-q-c"},
		{name: "model name without extension", variables: map[string]string{"model_name": "model.gguf"}, want: "model"},
		{name: "empty", variables: map[string]string{}, want: ""},
	}
	for _, tt := range variablesTests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resolveModelDirectory(tt.variables))
		})
	}
}

func TestMarkerHelpers(t *testing.T) {
	tests := []struct {
		name           string
		marker         *downloadMarker
		filename       string
		wantCovers     bool
		wantMultimodal bool
	}{
		{name: "nil marker", marker: nil, filename: "model.gguf", wantCovers: false},
		{name: "no patterns covers everything", marker: &downloadMarker{}, filename: "model.gguf", wantCovers: true},
		{name: "matching pattern", marker: &downloadMarker{FilePatterns: []string{"*Q4*.gguf"}}, filename: "model-Q4.gguf", wantCovers: true},
		{name: "other quantization", marker: &downloadMarker{FilePatterns: []string{"*Q8*.gguf"}}, filename: "model-Q4.gguf", wantCovers: false},
		{name: "projector pattern is multimodal", marker: &downloadMarker{FilePatterns: []string{"mmproj-*.gguf"}}, filename: "mmproj-F16.gguf", wantCovers: true, wantMultimodal: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantCovers, markerCoversFile(tt.marker, tt.filename))
			assert.Equal(t, tt.wantMultimodal, markerIsMultimodal(tt.marker))
		})
	}
}

func TestDiskScanToleratesMalformedMetadataAndUsesHostPaths(t *testing.T) {
	modelsDir := t.TempDir()
	modelFile := filepath.Join(modelsDir, "llamacpp", "org", "repo", "model-Q4.gguf")
	require.NoError(t, os.MkdirAll(filepath.Dir(modelFile), 0o755))
	require.NoError(t, os.WriteFile(modelFile, []byte("gguf"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(modelFile), metadataFileName), []byte("models: [not-valid"), 0o644))

	scanned := findLlamaCppModels(modelsDir, nil)
	require.Len(t, scanned, 1)
	assert.True(t, scanned[0].entry.Installed)
	assert.Equal(t, modelFile, scanned[0].entry.Path)
	assert.Nil(t, scanned[0].entry.Metadata)
}

func TestDiskListingPreloadedAndPendingCatalog(t *testing.T) {
	modelsDir := t.TempDir()
	preloaded := AIModel{
		ID: "preloaded", Name: "Preloaded", Origin: CuratedOrigin,
		Deployment: &ModelDeployment{Handler: aiHubHandler, PreLoaded: true},
		Metadata:   map[string]string{"model_size_mb": "46"},
		Bricks:     []BrickConfig{{ID: "arduino:tts"}},
	}
	pending := AIModel{
		ID: "pending", Name: "Pending", Origin: CuratedOrigin,
		Deployment: &ModelDeployment{Handler: hfHandler, Variables: []map[string]PlatformDeploymentConfig{
			{"unoq": {Variables: map[string]string{
				"models_repository": "llamacpp",
				"model_directory":   "org/repo",
				"model_url":         "https://huggingface.co/org/repo/resolve/main/model-Q4.gguf",
			}}},
		}},
		Bricks: []BrickConfig{{ID: "arduino:llm"}},
	}
	entries := buildDiskListing(modelsDir, "unoq", []AIModel{preloaded, pending})
	require.Len(t, entries, 2)
	assert.Equal(t, handlerModelEntry{
		ID:          "preloaded",
		Name:        "Preloaded",
		Handler:     aiHubHandler,
		Runtime:     "qnn",
		Publisher:   "qualcomm-ai-hub",
		ModelOrigin: builtInOriginListing,
		Installed:   true,
		ModelSizeMB: new(46.0),
	}, entries[0])
	assert.Equal(t, "pending", entries[1].ID)
	assert.False(t, entries[1].Installed)
	assert.False(t, entries[1].Downloading)
	assert.Nil(t, entries[1].DiskSizeMB)
}

func TestReadMetadataDirToleratesMalformedEntries(t *testing.T) {
	dir := t.TempDir()
	content := `models:
  - not-a-mapping
  - model_id: bad-files
    files: not-a-list
  - model_id: good
    model_origin: user
    handler: hf-handler
    files:
      - model.gguf
      - 42
    inputs:
      model_url: https://huggingface.co/org/repo/resolve/main/model.gguf
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, metadataFileName), []byte(content), 0o644))

	doc := readMetadataDir(dir)
	records := metadataRecords(doc)
	require.Len(t, records, 2)
	assert.Equal(t, "bad-files", records[0].ModelID)
	assert.Empty(t, records[0].Files)
	assert.Equal(t, "good", records[1].ModelID)
	assert.Equal(t, []string{"model.gguf"}, records[1].Files)
	assert.Equal(t, "https://huggingface.co/org/repo/resolve/main/model.gguf", records[1].inputStrings()["model_url"])
}

func TestHFRepoID(t *testing.T) {
	tests := []struct {
		name     string
		modelURL string
		want     string
	}{
		{name: "two-field compact key", modelURL: "org/repo:Q4_0", want: "org/repo"},
		{name: "three-field compact key", modelURL: "model:org/repo:Q4_0", want: "org/repo"},
		{name: "whitespace trimmed", modelURL: "  org/repo:Q4_0 \n", want: "org/repo"},
		{name: "uppercase host", modelURL: "https://HUGGINGFACE.CO/org/repo/resolve/main/model.gguf", want: "org/repo"},
		{name: "escaped path", modelURL: "https://huggingface.co/My%20Org/My%20Repo/resolve/main/model.gguf", want: "My Org/My Repo"},
		{name: "other host", modelURL: "https://example.com/org/repo/resolve/main/model.gguf", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, hfRepoID(tt.modelURL))
		})
	}
}

func TestDeclaredGGUFDeclarationsRequireExplicitModelDirectory(t *testing.T) {
	platformVariables := func(id string, variables map[string]string) AIModel {
		return AIModel{
			ID:     id,
			Origin: CuratedOrigin,
			Deployment: &ModelDeployment{Variables: []map[string]PlatformDeploymentConfig{
				{"unoq": {Variables: variables}},
			}},
		}
	}
	derived := platformVariables("derived", map[string]string{
		"models_repository": "llamacpp",
		"model_name":        "m",
		"model_type":        "t",
		"quantization":      "q",
		"chipset":           "c",
		"model_url":         "https://huggingface.co/org/repo/resolve/main/m.gguf",
	})
	explicit := platformVariables("explicit", map[string]string{
		"models_repository": "llamacpp",
		"model_directory":   "/org/repo/",
		"model_url":         "https://huggingface.co/org/repo/resolve/main/m.gguf",
	})

	declarations := declaredGGUFDeclarations([]AIModel{derived, explicit})
	require.Len(t, declarations, 1)
	assert.Equal(t, ggufDeclaration{
		directory: "org/repo",
		filename:  "m.gguf",
		modelID:   "explicit",
	}, declarations[0])
}

func TestMergedCuratedEntryClearsStaleDiskSize(t *testing.T) {
	modelsDir := t.TempDir()
	modelDir := filepath.Join(modelsDir, "llamacpp", "model-dir")
	require.NoError(t, os.MkdirAll(modelDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(modelDir, "model.gguf"), []byte("gguf"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(modelDir, metadataFileName), []byte(`models:
  - model_id: llamacpp:model-multimodal
    model_origin: user
    handler: hf-handler
    files:
      - model.gguf
      - mmproj-f16.gguf
`), 0o644))

	model := AIModel{
		ID:     "curated",
		Name:   "Curated",
		Origin: CuratedOrigin,
		Deployment: &ModelDeployment{Handler: hfHandler, Variables: []map[string]PlatformDeploymentConfig{
			{"unoq": {Variables: map[string]string{
				"models_repository": "llamacpp",
				"model_directory":   "model-dir",
				"model_url":         "https://huggingface.co/org/repo/resolve/main/model.gguf",
			}}},
		}},
	}

	entries := buildDiskListing(modelsDir, "unoq", []AIModel{model})
	require.Len(t, entries, 1)
	assert.Equal(t, "curated", entries[0].ID)
	assert.False(t, entries[0].Installed)
	assert.Nil(t, entries[0].DiskSizeMB)
}
