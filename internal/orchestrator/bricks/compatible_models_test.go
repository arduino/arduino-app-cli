// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iter"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	apimodels "github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

const compatibleModelsBricksYAML = `bricks:
- id: arduino:tts
  name: TTS
  author: Arduino
- id: arduino:audio_classification
  name: Audio Classification
  author: Arduino
- id: arduino:image_classification
  name: Image Classification
  author: Arduino
- id: arduino:object_detection
  name: Object Detection
  author: Arduino
- id: arduino:builtin_brick
  name: Builtin Brick
  author: Arduino
- id: arduino:llm
  name: LLM
  author: Arduino
- id: arduino:vlm
  name: VLM
  author: Arduino
- id: arduino:multimodal_llm
  name: Multimodal LLM
  author: Arduino
- id: arduino:decision_model
  name: Decision Model
  author: Arduino
- id: arduino:weather_forecast
  name: Weather Forecast
  author: Arduino
`

const compatibleModelsListYAML = `models:
  - curated-preloaded:
      name: "Curated Preloaded"
      description: "A preloaded curated model."
      bricks:
        - id: "arduino:tts"
      deployment:
        handler: "hf-handler"
        pre-loaded: true
  - curated-downloadable:
      name: "Curated Downloadable"
      description: "A downloadable curated model."
      bricks:
        - id: "arduino:audio_classification"
      deployment:
        handler: "ai-hub-handler"
        pre-loaded: false
        platforms:
          - unoq:
              variables:
                models_repository: "ai-hub"
                model_directory: "curated-downloadable"
  - "ei:curated-classifier":
      name: "Curated Edge Impulse Classifier"
      description: "An Edge Impulse model declared in models-list.yaml."
      bricks:
        - id: "arduino:image_classification"
      deployment:
        handler: "ei-handler"
        pre-loaded: false
        platforms:
          - unoq:
              variables:
                models_repository: "edge-impulse"
                model_directory: "curated-classifier"
  - curated-builtin:
      name: "Curated Builtin"
      description: "A built-in model without a deployment."
      bricks:
        - id: "arduino:builtin_brick"
  - curated-other-board:
      name: "Curated Other Board"
      description: "A model only supported on another board."
      supported_boards: ["some-other-board"]
      bricks:
        - id: "arduino:tts"
      deployment:
        handler: "ai-hub-handler"
        pre-loaded: false
        platforms:
          - some-other-board:
              variables:
                models_repository: "ai-hub"
                model_directory: "curated-other-board"
`

const compatibleModelsHandlersYAML = `listing:
  image: test-registry/models-downloader:test
  volumes:
    - ${MODELS_PATH}:/models
  command: ["/app/list_models.sh"]
handlers:
  - ai-hub-handler:
      image: test-registry/models-downloader:test
      volumes:
        - ${MODELS_PATH}:/models
      actions:
        - download:
            command: ["/app/ai_hub/ai_hub_model_downloader.sh"]
        - delete:
            command: ["/app/ai_hub/ai_hub_model_remover.sh"]
        - check:
            command: ["/app/ai_hub/ai_hub_model_checker.sh"]
  - ei-handler:
      image: test-registry/models-downloader:test
      volumes:
        - ${MODELS_PATH}:/models
      actions:
        - download:
            command: ["/app/edge_impulse/ei_model_downloader.sh"]
        - delete:
            command: ["/app/edge_impulse/ei_model_remover.sh"]
        - check:
            command: ["/app/edge_impulse/ei_model_checker.sh"]
  - hf-handler:
      image: test-registry/models-downloader:test
      volumes:
        - ${MODELS_PATH}/llamacpp:/models
      actions:
        - download:
            command: ["/app/hugging_face/hf_model_downloader.sh"]
        - delete:
            command: ["/app/hugging_face/hf_model_remover.sh"]
        - check:
            command: ["/app/hugging_face/hf_model_checker.sh"]
`

const compatibleModelsCustomYAML = `id: "ei-model-990187-1"
name: "Custom EI Model 990187"
description: "A custom Edge Impulse model for object detection."
bricks:
  - id: "arduino:object_detection"
    model_configuration:
      "EI_OBJ_DETECTION_MODEL": "/models/custom/ei-model-990187-1.eim"
metadata:
  source: "edgeimpulse"
  ei-project-id: 990187
`

// compatibleModelsListing returns the fields the Go reader consumes from the listing.
// Every scenario also writes the files that make the Python container produce its entries.
func compatibleModelsListing(entries ...string) string {
	models := []string{
		`{"id":"curated-preloaded","name":"Curated Preloaded","handler":"hf-handler","model_origin":"built_in","installed":true}`,
		`{"id":"curated-downloadable","name":"Curated Downloadable","handler":"ai-hub-handler","model_origin":"built_in","installed":false}`,
		`{"id":"ei:curated-classifier","name":"Curated Edge Impulse Classifier","handler":"ei-handler","model_origin":"built_in","installed":false}`,
	}
	models = append(models, entries...)
	return `{"event":"info","models":[` + strings.Join(models, ",") + `]}`
}

func hfDownloadRecord(modelID, origin, handler, modelURL, files string) string {
	return fmt.Sprintf(`  - model_id: %s
    model_origin: %s
    handler: %s
    inputs: {models_repository: llamacpp, model_url: %s}
    files: [%s]`, modelID, origin, handler, modelURL, files)
}

func hfMetadata(records ...string) string {
	return "models:\n" + strings.Join(records, "\n") + "\n"
}

func writeTestFile(t *testing.T, file *paths.Path, content string) {
	t.Helper()
	require.NoError(t, file.Parent().MkdirAll())
	require.NoError(t, file.WriteFile([]byte(content)))
}

func newCompatibleModelsService(t *testing.T, cli client.APIClient, extraModelsYAML string) (*Service, *app.ArduinoApp, *paths.Path) {
	t.Helper()

	bricksDir := paths.New(t.TempDir())
	writeTestFile(t, bricksDir.Join("bricks-list.yaml"), compatibleModelsBricksYAML)
	bricksIndex, err := bricksindex.Load(platform.Platform{BoardName: platform.BoardUnoQ}, bricksDir)
	require.NoError(t, err)

	assetsDir := paths.New(t.TempDir())
	writeTestFile(t, assetsDir.Join("models-list.yaml"), compatibleModelsListYAML+extraModelsYAML)
	writeTestFile(t, assetsDir.Join("models-handlers.yaml"), compatibleModelsHandlersYAML)

	customModelsDir := paths.New(t.TempDir())
	writeTestFile(t, customModelsDir.Join("custom-ei", "model.yaml"), compatibleModelsCustomYAML)

	modelsDir := paths.New(t.TempDir())

	modelsIndex, err := modelsindex.Load(
		platform.Platform{BoardName: platform.BoardUnoQ},
		assetsDir,
		modelsDir,
		customModelsDir,
		cli,
		config.Configuration{},
	)
	require.NoError(t, err)

	svc := NewService(modelsIndex, bricksIndex, nil)
	a := &app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{
		{ID: "arduino:tts"},
		{ID: "arduino:audio_classification"},
		{ID: "arduino:image_classification"},
		{ID: "arduino:object_detection"},
		{ID: "arduino:builtin_brick"},
		{ID: "arduino:llm"},
		{ID: "arduino:vlm"},
		{ID: "arduino:multimodal_llm"},
		{ID: "arduino:decision_model"},
		{ID: "arduino:weather_forecast"},
	}}}
	return svc, a, modelsDir
}

func compatibleModel(id, name, description string) AIModel {
	return AIModel{ID: apimodels.EncodeModelID(id), Name: name, Description: description}
}

func compatibleModelsForBrick(t *testing.T, svc *Service, a *app.ArduinoApp, brickID string) []AIModel {
	t.Helper()
	details, err := svc.AppBrickInstanceDetails(t.Context(), a, brickID)
	require.NoError(t, err)
	require.NotNil(t, details.CompatibleModels)
	return details.CompatibleModels
}

func TestAppBrickInstanceDetailsCompatibleModels(t *testing.T) {
	tests := []struct {
		name    string
		brickID string
		want    []AIModel
	}{
		{
			name:    "curated pre-loaded model in models-list.yaml",
			brickID: "arduino:tts",
			want:    []AIModel{compatibleModel("curated-preloaded", "Curated Preloaded", "A preloaded curated model.")},
		},
		{
			name:    "curated downloadable model in models-list.yaml",
			brickID: "arduino:audio_classification",
			want:    []AIModel{compatibleModel("curated-downloadable", "Curated Downloadable", "A downloadable curated model.")},
		},
		{
			name:    "curated Edge Impulse model in models-list.yaml",
			brickID: "arduino:image_classification",
			want: []AIModel{compatibleModel(
				"ei:curated-classifier",
				"Curated Edge Impulse Classifier",
				"An Edge Impulse model declared in models-list.yaml.",
			)},
		},
		{
			name:    "built-in model without a deployment",
			brickID: "arduino:builtin_brick",
			want:    []AIModel{compatibleModel("curated-builtin", "Curated Builtin", "A built-in model without a deployment.")},
		},
		{
			name:    "custom Edge Impulse model from the custom models directory",
			brickID: "arduino:object_detection",
			want: []AIModel{compatibleModel(
				"ei-model-990187-1",
				"Custom EI Model 990187",
				"A custom Edge Impulse model for object detection.",
			)},
		},
		{
			name:    "no Hugging Face model without files or a declaration",
			brickID: "arduino:llm",
			want:    []AIModel{},
		},
		{
			name:    "brick with no compatible model",
			brickID: "arduino:weather_forecast",
			want:    []AIModel{},
		},
	}

	listings := []struct {
		name string
		run  func(image string, cmd []string) (string, int)
	}{
		{
			name: "successful listing",
			run: func(image string, cmd []string) (string, int) {
				return compatibleModelsListing(), 0
			},
		},
		{
			name: "listing command fails",
			run:  func(image string, cmd []string) (string, int) { return "", 1 },
		},
		{
			name: "listing output is malformed",
			run: func(image string, cmd []string) (string, int) {
				return "not-json", 0
			},
		},
	}

	for _, listing := range listings {
		t.Run(listing.name, func(t *testing.T) {
			cli := newListingDockerClient(listing.run)
			svc, a, _ := newCompatibleModelsService(t, cli, "")
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					got := compatibleModelsForBrick(t, svc, a, tt.brickID)
					require.ElementsMatch(t, tt.want, got)
				})
			}
		})
	}
}

func TestAppBrickInstanceDetailsCompatibleHuggingFaceModels(t *testing.T) {
	tests := []struct {
		name            string
		extraModelsYAML string
		files           map[string]string
		listing         []string
		want            map[string][]AIModel
	}{
		{
			name: "user text and multimodal models",
			files: map[string]string{
				"llamacpp/org/repo/model-Q4.gguf":   "gguf",
				"llamacpp/org/repo/mmproj-F16.gguf": "projector",
				"llamacpp/org/repo/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:org/repo/model-Q4", "user", "hf-handler", "https://huggingface.co/org/repo/resolve/main/model-Q4.gguf", "model-Q4.gguf"),
					hfDownloadRecord("llamacpp:org/repo/model-Q4-multimodal", "user", "hf-handler", "https://huggingface.co/org/repo/resolve/main/model-Q4.gguf", "model-Q4.gguf, mmproj-F16.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:org/repo/model-Q4","name":"org/repo/model-Q4","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:org/repo/model-Q4","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/org/repo/resolve/main/model-Q4.gguf"}}}`,
				`{"id":"llamacpp:org/repo/model-Q4-multimodal","name":"org/repo/model-Q4-multimodal","handler":"hf-handler","model_origin":"user","installed":true,
				  "mmproj":"/models/llamacpp/org/repo/mmproj-F16.gguf",
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:org/repo/model-Q4-multimodal","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/org/repo/resolve/main/model-Q4.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {
					compatibleModel("llamacpp:org/repo/model-Q4", "org/repo/model-Q4", ""),
				},
				"arduino:vlm": {
					compatibleModel("llamacpp:org/repo/model-Q4-multimodal", "org/repo/model-Q4-multimodal", ""),
				},
				"arduino:multimodal_llm": {
					compatibleModel("llamacpp:org/repo/model-Q4-multimodal", "org/repo/model-Q4-multimodal", ""),
				},
				"arduino:decision_model": {
					compatibleModel("llamacpp:org/repo/model-Q4", "org/repo/model-Q4", ""),
					compatibleModel("llamacpp:org/repo/model-Q4-multimodal", "org/repo/model-Q4-multimodal", ""),
				},
			},
		},
		{
			name: "recordless GGUF is ignored",
			files: map[string]string{
				"llamacpp/org/legacy/legacy.gguf": "gguf",
			},
			listing: []string{
				`{"id":"llamacpp:legacy","name":"legacy","handler":"hf-handler","model_origin":"user","installed":true}`,
			},
			want: map[string][]AIModel{
				"arduino:llm":            {},
				"arduino:decision_model": {},
			},
		},
		{
			name: "download record naming another model is ignored",
			files: map[string]string{
				"llamacpp/org/mismatch/mismatch.gguf": "gguf",
				"llamacpp/org/mismatch/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:org/mismatch/another-model", "user", "hf-handler", "https://huggingface.co/org/mismatch/resolve/main/mismatch.gguf", "mismatch.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:org/mismatch/mismatch","name":"org/mismatch/mismatch","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:org/mismatch/another-model","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/org/mismatch/resolve/main/mismatch.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm":            {},
				"arduino:decision_model": {},
			},
		},
		{
			name: "download record with an unknown handler is ignored",
			files: map[string]string{
				"llamacpp/org/unknown/unknown-handler.gguf": "gguf",
				"llamacpp/org/unknown/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:org/unknown/unknown-handler", "user", "missing-handler", "https://huggingface.co/org/unknown/resolve/main/unknown-handler.gguf", "unknown-handler.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:org/unknown/unknown-handler","name":"org/unknown/unknown-handler","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"missing-handler","model_id":"llamacpp:org/unknown/unknown-handler","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/org/unknown/resolve/main/unknown-handler.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm":            {},
				"arduino:decision_model": {},
			},
		},
		{
			name: "built-in record without a catalog declaration keeps its stem identity",
			files: map[string]string{
				"llamacpp/org/builtin/builtin-origin.gguf": "gguf",
				"llamacpp/org/builtin/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:builtin-origin", "built_in", "hf-handler", "https://huggingface.co/org/builtin/resolve/main/builtin-origin.gguf", "builtin-origin.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:builtin-origin","name":"builtin-origin","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:builtin-origin","model_origin":"built_in","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/org/builtin/resolve/main/builtin-origin.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {
					compatibleModel("llamacpp:builtin-origin", "builtin-origin", ""),
				},
				"arduino:decision_model": {
					compatibleModel("llamacpp:builtin-origin", "builtin-origin", ""),
				},
			},
		},
		{
			name: "same filename in two repositories stays distinct",
			files: map[string]string{
				"llamacpp/acme/one/shared-Q4.gguf": "gguf one",
				"llamacpp/acme/two/shared-Q4.gguf": "gguf two",
				"llamacpp/acme/one/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:acme/one/shared-Q4", "user", "hf-handler", "https://huggingface.co/acme/one/resolve/main/shared-Q4.gguf", "shared-Q4.gguf"),
				),
				"llamacpp/acme/two/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:acme/two/shared-Q4", "user", "hf-handler", "https://huggingface.co/acme/two/resolve/main/shared-Q4.gguf", "shared-Q4.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:acme/one/shared-Q4","name":"acme/one/shared-Q4","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:acme/one/shared-Q4","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/acme/one/resolve/main/shared-Q4.gguf"}}}`,
				`{"id":"llamacpp:acme/two/shared-Q4","name":"acme/two/shared-Q4","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:acme/two/shared-Q4","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/acme/two/resolve/main/shared-Q4.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {
					compatibleModel("llamacpp:acme/one/shared-Q4", "acme/one/shared-Q4", ""),
					compatibleModel("llamacpp:acme/two/shared-Q4", "acme/two/shared-Q4", ""),
				},
				"arduino:decision_model": {
					compatibleModel("llamacpp:acme/one/shared-Q4", "acme/one/shared-Q4", ""),
					compatibleModel("llamacpp:acme/two/shared-Q4", "acme/two/shared-Q4", ""),
				},
			},
		},
		{
			name: "only the text record exists beside a projector",
			files: map[string]string{
				"llamacpp/partial/text/text-Q4.gguf":    "gguf",
				"llamacpp/partial/text/mmproj-F16.gguf": "projector",
				"llamacpp/partial/text/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:partial/text/text-Q4", "user", "hf-handler", "https://huggingface.co/partial/text/resolve/main/text-Q4.gguf", "text-Q4.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:partial/text/text-Q4","name":"partial/text/text-Q4","handler":"hf-handler","model_origin":"user","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:partial/text/text-Q4","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/partial/text/resolve/main/text-Q4.gguf"}}}`,
				`{"id":"llamacpp:partial/text/text-Q4-multimodal","name":"partial/text/text-Q4-multimodal","handler":"hf-handler","model_origin":"user","installed":false,"mmproj":"/models/llamacpp/partial/text/mmproj-F16.gguf"}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {
					compatibleModel("llamacpp:partial/text/text-Q4", "partial/text/text-Q4", ""),
				},
				"arduino:vlm":            {},
				"arduino:multimodal_llm": {},
				"arduino:decision_model": {
					compatibleModel("llamacpp:partial/text/text-Q4", "partial/text/text-Q4", ""),
				},
			},
		},
		{
			name: "only the multimodal record exists",
			files: map[string]string{
				"llamacpp/partial/vision/vision-Q4.gguf":  "gguf",
				"llamacpp/partial/vision/mmproj-F16.gguf": "projector",
				"llamacpp/partial/vision/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:partial/vision/vision-Q4-multimodal", "user", "hf-handler", "https://huggingface.co/partial/vision/resolve/main/vision-Q4.gguf", "vision-Q4.gguf, mmproj-F16.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:partial/vision/vision-Q4","name":"partial/vision/vision-Q4","handler":"hf-handler","model_origin":"user","installed":false}`,
				`{"id":"llamacpp:partial/vision/vision-Q4-multimodal","name":"partial/vision/vision-Q4-multimodal","handler":"hf-handler","model_origin":"user","installed":true,
				  "mmproj":"/models/llamacpp/partial/vision/mmproj-F16.gguf",
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:partial/vision/vision-Q4-multimodal","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/partial/vision/resolve/main/vision-Q4.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {},
				"arduino:vlm": {
					compatibleModel("llamacpp:partial/vision/vision-Q4-multimodal", "partial/vision/vision-Q4-multimodal", ""),
				},
				"arduino:multimodal_llm": {
					compatibleModel("llamacpp:partial/vision/vision-Q4-multimodal", "partial/vision/vision-Q4-multimodal", ""),
				},
				"arduino:decision_model": {
					compatibleModel("llamacpp:partial/vision/vision-Q4-multimodal", "partial/vision/vision-Q4-multimodal", ""),
				},
			},
		},
		{
			name: "recorded model being downloaded again remains compatible",
			files: map[string]string{
				"llamacpp/pending/redownload/model-Q4.gguf": "gguf",
				"llamacpp/pending/redownload/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:pending/redownload/model-Q4", "user", "hf-handler", "https://huggingface.co/pending/redownload/resolve/main/model-Q4.gguf", "model-Q4.gguf"),
				),
				"llamacpp/pending/redownload/.download": `{"handler":"hf-handler","models_repository":"llamacpp","model_directory":"pending/redownload","model_url":"https://huggingface.co/pending/redownload/resolve/main/model-Q4.gguf","file_patterns":["model-Q4.gguf"]}`,
			},
			listing: []string{
				`{"id":"llamacpp:pending/redownload/model-Q4","name":"pending/redownload/model-Q4","handler":"hf-handler","model_origin":"user","installed":false,"downloading":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:pending/redownload/model-Q4","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/pending/redownload/resolve/main/model-Q4.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {
					compatibleModel("llamacpp:pending/redownload/model-Q4", "pending/redownload/model-Q4", ""),
				},
				"arduino:decision_model": {
					compatibleModel("llamacpp:pending/redownload/model-Q4", "pending/redownload/model-Q4", ""),
				},
			},
		},
		{
			name: "marker-only download is ignored",
			files: map[string]string{
				"llamacpp/pending/fresh/.download": `{"handler":"hf-handler","models_repository":"llamacpp","model_directory":"pending/fresh","model_url":"https://huggingface.co/pending/fresh/resolve/main/fresh-Q4.gguf","file_patterns":["fresh-Q4.gguf"]}`,
			},
			listing: []string{
				`{"id":"llamacpp:pending/fresh/fresh-Q4","name":"pending/fresh/fresh-Q4","handler":"hf-handler","model_origin":"user","installed":false,"downloading":true}`,
			},
			want: map[string][]AIModel{
				"arduino:llm":            {},
				"arduino:decision_model": {},
			},
		},
		{
			name: "curated GGUF models keep their catalog identities and bricks",
			extraModelsYAML: `  - "llamacpp:curated-text":
      name: "Curated Text"
      description: "A curated text GGUF model."
      bricks:
        - id: "arduino:llm"
      deployment:
        handler: "hf-handler"
        pre-loaded: false
        platforms:
          - unoq:
              variables:
                models_repository: "llamacpp"
                model_directory: "curated/repo"
                model_url: "https://huggingface.co/curated/repo/resolve/main/model-Q4.gguf"
  - "llamacpp:curated-multimodal":
      name: "Curated Multimodal"
      description: "A curated multimodal GGUF model."
      bricks:
        - id: "arduino:vlm"
      deployment:
        handler: "hf-handler"
        pre-loaded: false
        platforms:
          - unoq:
              variables:
                models_repository: "llamacpp"
                model_directory: "curated/repo"
                model_url: "https://huggingface.co/curated/repo/resolve/main/model-Q4.gguf"
                model_mmproj_url: "auto"
`,
			files: map[string]string{
				"llamacpp/curated/repo/model-Q4.gguf":   "gguf",
				"llamacpp/curated/repo/mmproj-F16.gguf": "projector",
				"llamacpp/curated/repo/.arduino_metadata.yaml": hfMetadata(
					hfDownloadRecord("llamacpp:curated-text", "built_in", "hf-handler", "https://huggingface.co/curated/repo/resolve/main/model-Q4.gguf", "model-Q4.gguf"),
					hfDownloadRecord("llamacpp:curated-multimodal", "built_in", "hf-handler", "https://huggingface.co/curated/repo/resolve/main/model-Q4.gguf", "model-Q4.gguf, mmproj-F16.gguf"),
				),
			},
			listing: []string{
				`{"id":"llamacpp:curated-text","name":"Curated Text","handler":"hf-handler","model_origin":"built_in","installed":true,
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:curated-text","model_origin":"built_in","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/curated/repo/resolve/main/model-Q4.gguf"}}}`,
				`{"id":"llamacpp:curated-multimodal","name":"Curated Multimodal","handler":"hf-handler","model_origin":"built_in","installed":true,
				  "mmproj":"/models/llamacpp/curated/repo/mmproj-F16.gguf",
				  "download_metadata":{"handler":"hf-handler","model_id":"llamacpp:curated-multimodal","model_origin":"built_in","inputs":{"models_repository":"llamacpp","model_url":"https://huggingface.co/curated/repo/resolve/main/model-Q4.gguf"}}}`,
			},
			want: map[string][]AIModel{
				"arduino:llm": {
					compatibleModel("llamacpp:curated-text", "Curated Text", "A curated text GGUF model."),
				},
				"arduino:vlm": {
					compatibleModel("llamacpp:curated-multimodal", "Curated Multimodal", "A curated multimodal GGUF model."),
				},
				"arduino:multimodal_llm": {},
				"arduino:decision_model": {},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli := newListingDockerClient(func(image string, cmd []string) (string, int) {
				return compatibleModelsListing(tt.listing...), 0
			})
			svc, a, modelsDir := newCompatibleModelsService(t, cli, tt.extraModelsYAML)
			for name, content := range tt.files {
				writeTestFile(t, modelsDir.Join(name), content)
			}
			for brickID, want := range tt.want {
				t.Run(brickID, func(t *testing.T) {
					got := compatibleModelsForBrick(t, svc, a, brickID)
					require.ElementsMatch(t, want, got)
				})
			}
		})
	}
}

// listingDockerClient intercepts the container calls dockerhelper.Run makes and returns
// the listing output a fake listing container would print.
type listingDockerClient struct {
	client.APIClient

	runFunc func(image string, cmd []string) (stdout string, exitCode int)

	mu        sync.Mutex
	idCounter int
	pending   map[string]*listingContainer
}

type listingContainer struct {
	attachConn net.Conn
	statusCh   chan container.WaitResponse
	errCh      chan error
}

func newListingDockerClient(runFunc func(image string, cmd []string) (stdout string, exitCode int)) *listingDockerClient {
	return &listingDockerClient{
		runFunc: runFunc,
		pending: make(map[string]*listingContainer),
	}
}

func (f *listingDockerClient) ContainerCreate(_ context.Context, _ client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idCounter++
	id := fmt.Sprintf("fake-%d", f.idCounter)
	f.pending[id] = &listingContainer{}
	return client.ContainerCreateResult{ID: id}, nil
}

func (f *listingDockerClient) ContainerWait(_ context.Context, id string, _ client.ContainerWaitOptions) client.ContainerWaitResult {
	statusCh := make(chan container.WaitResponse, 1)
	errCh := make(chan error, 1)
	f.mu.Lock()
	f.pending[id].statusCh = statusCh
	f.pending[id].errCh = errCh
	f.mu.Unlock()
	return client.ContainerWaitResult{Result: statusCh, Error: errCh}
}

func (f *listingDockerClient) ContainerAttach(_ context.Context, id string, _ client.ContainerAttachOptions) (client.ContainerAttachResult, error) {
	clientConn, serverConn := net.Pipe()
	f.mu.Lock()
	f.pending[id].attachConn = serverConn
	f.mu.Unlock()
	return client.ContainerAttachResult{HijackedResponse: client.HijackedResponse{
		Conn:   clientConn,
		Reader: bufio.NewReader(clientConn),
	}}, nil
}

func (f *listingDockerClient) ContainerStart(_ context.Context, id string, _ client.ContainerStartOptions) (client.ContainerStartResult, error) {
	f.mu.Lock()
	p := f.pending[id]
	delete(f.pending, id)
	f.mu.Unlock()

	go func() {
		stdout, exitCode := f.runFunc("", nil)
		if stdout != "" {
			writeListingStdoutFrame(p.attachConn, stdout)
		}
		p.attachConn.Close()
		p.statusCh <- container.WaitResponse{StatusCode: int64(exitCode)}
	}()
	return client.ContainerStartResult{}, nil
}

func (f *listingDockerClient) ContainerRemove(_ context.Context, _ string, _ client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	return client.ContainerRemoveResult{}, nil
}

func (f *listingDockerClient) ImagePull(_ context.Context, _ string, _ client.ImagePullOptions) (client.ImagePullResponse, error) {
	return listingPullResponse{ReadCloser: io.NopCloser(strings.NewReader(""))}, nil
}

type listingPullResponse struct {
	io.ReadCloser
}

func (listingPullResponse) JSONMessages(context.Context) iter.Seq2[jsonstream.Message, error] {
	return func(func(jsonstream.Message, error) bool) {}
}

func (listingPullResponse) Wait(context.Context) error { return nil }

func (f *listingDockerClient) ImageInspect(_ context.Context, _ string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	return client.ImageInspectResult{}, nil
}

func writeListingStdoutFrame(w io.Writer, payload string) {
	header := make([]byte, 8)
	header[0] = byte(stdcopy.Stdout)
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload))) // nolint:gosec // a test payload is small
	_, _ = w.Write(header)
	_, _ = io.WriteString(w, payload)
}
