// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/api/edgeimpulse"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex/custommodel"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

func TestBuildBrickConfigForEIModel(t *testing.T) {
	var yamlContent = `
bricks:
- id: arduino:image_classification
  model_configuration_variables:
    - EI_CLASSIFICATION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /opt/models/ei/
    description: path to the custom model directory
- id: arduino:object_detection
  model_configuration_variables:
    - EI_OBJ_DETECTION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /opt/models/ei/
    description: path to the custom model directory
- id: arduino:video_object_detection
  model_configuration_variables:
    - EI_V_OBJ_DETECTION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/ei-models
    description: Path to the custom model directory
    hidden: true
- id: arduino:video_object_tracking
  supported_boards:
    - ventunoq
  model_configuration_variables:
    - EI_V_OBJ_TRACKING_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/models/custom-ei
    description: Path to the custom model directory
    hidden: true
- id: arduino:visual_anomaly_detection
  model_configuration_variables:
    - EI_V_ANOMALY_DETECTION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /opt/models/ei/
    description: path to the custom model directory
- id: arduino:keyword_spotting
  model_configuration_variables:
    - EI_KEYWORD_SPOTTING_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/ei-models
    description: Path to the custom model directory
    hidden: true
- id: arduino:audio_classification
  model_configuration_variables:
    - EI_AUDIO_CLASSIFICATION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/ei-models
    description: Path to the custom model directory
    hidden: true
- id: arduino:motion_detection
  model_configuration_variables:
    - EI_MOTION_DETECTION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/ei-models
    description: Path to the custom model directory
    hidden: true
- id: arduino:vibration_anomaly_detection
  model_configuration_variables:
    - EI_VIBRATION_ANOMALY_DETECTION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/ei-models
    description: Path to the custom model directory
    hidden: true
- id: arduino:video_image_classification
  model_configuration_variables:
    - EI_V_CLASSIFICATION_MODEL
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/ei-models
    description: Path to the custom model directory
    hidden: true
`
	assetDir := paths.TempDir()
	err := assetDir.Join("bricks-list.yaml").WriteFile([]byte(yamlContent))
	require.NoError(t, err)

	brickIndex, err := bricksindex.Load(platform.GetPlatform(nil), assetDir)
	if err != nil {
		t.Fatalf("failed to load bricks index: %v", err)
	}

	edgeModelsDir := paths.New("/models/custom-ei/ei-xxxx-yyyy")
	blobModelsDir := paths.New("/models/custom-ei/ei-xxxx-yyyy")

	tests := []struct {
		name           string
		category       edgeimpulse.ProjectCategory
		learnBlocks    []edgeimpulse.ImpulseLearnBlock
		expectedIDs    []string
		expectedConfig []map[string]string
	}{
		{
			name:        "object detection",
			category:    edgeimpulse.ProjectCategoryObjectDetection,
			learnBlocks: nil,
			expectedIDs: []string{
				"arduino:object_detection",
				"arduino:video_object_detection",
			},
			expectedConfig: []map[string]string{
				{
					"CUSTOM_MODEL_PATH":      "/models/custom-ei/ei-xxxx-yyyy",
					"EI_OBJ_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
				{
					"CUSTOM_MODEL_PATH":        "/models/custom-ei/ei-xxxx-yyyy",
					"EI_V_OBJ_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
			},
		},
		{
			name:     "Images with visual anomaly learning block",
			category: edgeimpulse.ProjectCategoryImages,
			learnBlocks: []edgeimpulse.ImpulseLearnBlock{
				{
					Type: edgeimpulse.KerasVisualAnomaly,
				},
			},
			expectedIDs: []string{
				"arduino:visual_anomaly_detection",
			},
			expectedConfig: []map[string]string{
				{
					"CUSTOM_MODEL_PATH":            "/models/custom-ei/ei-xxxx-yyyy",
					"EI_V_ANOMALY_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
			},
		},
		{
			name:        "Images without visual anomaly learning block",
			category:    edgeimpulse.ProjectCategoryImages,
			learnBlocks: nil,
			expectedIDs: []string{
				"arduino:image_classification",
				"arduino:video_image_classification"},

			expectedConfig: []map[string]string{
				{
					"CUSTOM_MODEL_PATH":       "/models/custom-ei/ei-xxxx-yyyy",
					"EI_CLASSIFICATION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
				{
					"CUSTOM_MODEL_PATH":         "/models/custom-ei/ei-xxxx-yyyy",
					"EI_V_CLASSIFICATION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
			},
		},
		{
			name:        "Keyword spotting",
			category:    edgeimpulse.ProjectCategoryKeywordSpotting,
			learnBlocks: nil,
			expectedIDs: []string{"arduino:audio_classification", "arduino:keyword_spotting"},
			expectedConfig: []map[string]string{
				{
					"CUSTOM_MODEL_PATH":             "/models/custom-ei/ei-xxxx-yyyy",
					"EI_AUDIO_CLASSIFICATION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
				{
					"CUSTOM_MODEL_PATH":         "/models/custom-ei/ei-xxxx-yyyy",
					"EI_KEYWORD_SPOTTING_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
			},
		},
		{
			name:        "Audio classification",
			category:    edgeimpulse.ProjectCategoryAudio,
			learnBlocks: nil,
			expectedIDs: []string{"arduino:audio_classification"},
			expectedConfig: []map[string]string{
				{
					"CUSTOM_MODEL_PATH":             "/models/custom-ei/ei-xxxx-yyyy",
					"EI_AUDIO_CLASSIFICATION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
			},
		},
		{
			name:        "Accelerometer",
			category:    edgeimpulse.ProjectCategoryAccelerometer,
			learnBlocks: nil,
			expectedIDs: []string{"arduino:motion_detection", "arduino:vibration_anomaly_detection"},
			expectedConfig: []map[string]string{
				{
					"CUSTOM_MODEL_PATH":         "/models/custom-ei/ei-xxxx-yyyy",
					"EI_MOTION_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
				{
					"CUSTOM_MODEL_PATH":                    "/models/custom-ei/ei-xxxx-yyyy",
					"EI_VIBRATION_ANOMALY_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := buildBrickConfigForEIModel(
				brickIndex,
				&tt.category,
				tt.learnBlocks,
				nil,
				edgeModelsDir,
				blobModelsDir,
			)

			require.NoError(t, err)
			require.Len(t, result, len(tt.expectedIDs))

			for i, expectedID := range tt.expectedIDs {
				require.Equal(t, expectedID, result[i].ID)
				require.Equal(t, tt.expectedConfig[i], result[i].ModelConfiguration)
			}
		})
	}

	detectionBricks := []custommodel.BrickConfig{
		{ID: "arduino:object_detection", ModelConfiguration: map[string]string{
			"CUSTOM_MODEL_PATH":      "/models/custom-ei/ei-xxxx-yyyy",
			"EI_OBJ_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
		}},
		{ID: "arduino:video_object_detection", ModelConfiguration: map[string]string{
			"CUSTOM_MODEL_PATH":        "/models/custom-ei/ei-xxxx-yyyy",
			"EI_V_OBJ_DETECTION_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
		}},
	}
	trackingBrick := custommodel.BrickConfig{ID: "arduino:video_object_tracking", ModelConfiguration: map[string]string{
		"CUSTOM_MODEL_PATH":       "/models/custom-ei/ei-xxxx-yyyy",
		"EI_V_OBJ_TRACKING_MODEL": "/models/custom-ei/ei-xxxx-yyyy",
	}}
	objectTrackingTests := []struct {
		name      string
		boardName string
		blockType string
		expected  []custommodel.BrickConfig
	}{
		{
			name:      "object detection with an object tracking block",
			boardName: platform.BoardVentunoQ,
			blockType: "object-tracking",
			expected:  append(slices.Clone(detectionBricks), trackingBrick),
		},
		{
			name:      "object detection with a SORT object tracking block",
			boardName: platform.BoardVentunoQ,
			blockType: "sort-object-tracking",
			expected:  append(slices.Clone(detectionBricks), trackingBrick),
		},
		{
			name:      "object detection with an object tracking block on a board without the tracking brick",
			boardName: platform.BoardUnoQ,
			blockType: "object-tracking",
			expected:  detectionBricks,
		},
	}

	for _, tt := range objectTrackingTests {
		t.Run(tt.name, func(t *testing.T) {
			boardIndex, err := bricksindex.Load(platform.Platform{BoardName: tt.boardName}, assetDir)
			require.NoError(t, err)
			category := edgeimpulse.ProjectCategoryObjectDetection

			result, err := buildBrickConfigForEIModel(
				boardIndex,
				&category,
				nil,
				[]edgeimpulse.ImpulsePostProcessingBlock{{Type: tt.blockType}},
				edgeModelsDir,
				blobModelsDir,
			)

			require.NoError(t, err)
			require.Equal(t, tt.expected, result)
		})
	}
}

const impulseInfoJSON = `{
	"success": true,
	"impulse": {
		"id": 1,
		"name": "My Impulse",
		"created": true,
		"configured": true,
		"complete": true
	}
}`

type mockResponse struct {
	status int
	body   string
}

func setupMockEIServer(t *testing.T, responses map[string]mockResponse, calls *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.URL.Path)
		t.Logf("Received >%s<\n", r.URL.Path)
		res, ok := responses[r.URL.Path]
		if !ok {
			t.Logf("DEBUG: Mock received unhandled path: >%s< >%s<\n", r.Method, r.URL.String())
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error": "path not mocked"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.status)
		_, _ = w.Write([]byte(res.body))
	}))
}

func TestInstallEIModel_WhenModelIsNotBuilt_ThanTriggerTheBuild(t *testing.T) {
	trackActualServercalls := []string{}

	// GetProjectInfo
	projectInfoJSON := `{
		"success": true,
		"project": {
			"id": 100,
			"name": "Imola-Model",
			"description": "Optimized model for aarch64",
			"category": "missing-category",
			"lastModified": "2026-02-05T12:00:00Z"
		},
		"impulse": {
			"created": true,
			"configured": true,
			"complete": true
		}
  	}`

	// Build
	buildOnDeviceJSON := `{
    "success": true,
    "id": 99988,
    "deploymentVersion": 1,
    "error": null
   }`

	// WaitForBuildCompletion: job status response
	waitForbuildCompletionJSON := `{
		"success": true,
		"job": {
			"id": 99988,
			"finished": "2026-02-05T18:00:00Z",
			"finishedSuccessful": true,
			"jobType": "build-on-device"
		}
	}`

	responses := map[string]mockResponse{
		"/api/100":                               {status: http.StatusOK, body: projectInfoJSON},
		"/api/100/deployment/history":            {status: http.StatusOK, body: `{"success": true, "deployments": []}`},
		"/api/100/jobs/build-ondevice-model":     {status: http.StatusOK, body: buildOnDeviceJSON},
		"/api/100/jobs/99988/status":             {status: http.StatusOK, body: waitForbuildCompletionJSON},
		"/api/100/deployment/history/1/download": {status: http.StatusOK, body: `fake-binary-data`},
		"/api/100/impulse":                       {status: http.StatusOK, body: impulseInfoJSON},
	}
	server := setupMockEIServer(t, responses, &trackActualServercalls)
	defer server.Close()

	// arrange
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, _ := edgeimpulse.NewEIClient("fake-key", *serverURL)

	// act
	projectId := 100
	impulseId := 1
	tempDir := t.TempDir()
	result, err := InstallEIModel(context.Background(), nil, &modelsindex.ModelsIndex{}, nil, client, paths.New(tempDir), platform.Platform{BoardName: "unoq"}, projectId, impulseId)

	// assert
	require.NoError(t, err)
	require.Equal(t, "Imola-Model", result.Name)
	require.Equal(t, "edgeimpulse", result.Metadata["source"])

	// assert mock calls
	expectedCalls := []string{
		"/api/100",
		"/api/100/deployment/history",
		"/api/100/jobs/build-ondevice-model",
		"/api/100/jobs/99988/status",
		"/api/100/deployment/history/1/download",
		"/api/100/impulse",
	}
	assertServerCalls(trackActualServercalls, expectedCalls, t)
}

func TestInstallEIModel_WhenModelIsNotFullyTrained_ThanRaiseError(t *testing.T) {
	trackActualServercalls := []string{}

	// GetProjectInfo
	projectInfoJSON := `{
		"success": true,
		"project": {
			"id": 100,
			"name": "Imola-Model",
			"description": "Optimized model for aarch64",
			"category": "missing-category",
			"lastModified": "2026-02-05T12:00:00Z"
		}
	}`

	responses := map[string]mockResponse{
		"/api/100": {status: http.StatusOK, body: projectInfoJSON},
	}
	server := setupMockEIServer(t, responses, &trackActualServercalls)
	defer server.Close()

	// arrange
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, _ := edgeimpulse.NewEIClient("fake-key", *serverURL)

	// act
	projectId := 100
	impulseId := 1
	tempDir := t.TempDir()
	_, err = InstallEIModel(context.Background(), nil, &modelsindex.ModelsIndex{}, nil, client, paths.New(tempDir), platform.Platform{BoardName: "unoq"}, projectId, impulseId)

	// assert
	require.Equal(t, "impulse not ready for deployment for project 100 impulse 1", err.Error())

	// assert mock calls
	expectedCalls := []string{
		"/api/100",
	}
	assertServerCalls(trackActualServercalls, expectedCalls, t)
}

func TestInstallEIModel_WhenModelIsBuilt_DoNotTriggerTheBuild_and_StoreSucceeded(t *testing.T) {
	trackActualServercalls := []string{}

	// GetProjectInfo
	projectInfoJSON := `{
		"success": true,
		"project": {
			"id": 100,
			"name": "Imola-Model",
			"description": "Optimized model for aarch64",
			"category": "missing-category",
			"lastModified": "2026-02-05T12:00:00Z"
		},
		"impulse": {
			"created": true,
			"configured": true,
			"complete": true
		}
  	}`

	// GetDeploymentHistory
	deploymentHistoryJson := `{
    "success": true,
    "totalDeploymentCount": 1,
    "deployments": [
        {
            "created": "2026-02-10T10:00:00Z",
            "deploymentFormat": "runner-linux-aarch64",
            "deploymentVersion": 5,
            "downloadUrl": "/api/v1/projects/100/deployment/download",
            "engine": "tflite",
            "modelType": "float32",
            "impulseHasChangedSinceDeployment": false,
            "impulseId": 1,
            "impulseIsDeleted": false,
            "impulseName": "Imola-Project"
        }
    ]
	}`

	responses := map[string]mockResponse{
		"/api/100":                               {status: http.StatusOK, body: projectInfoJSON},
		"/api/100/deployment/history":            {status: http.StatusOK, body: deploymentHistoryJson},
		"/api/100/deployment/history/5/download": {status: http.StatusOK, body: `fake-binary-data`},
		"/api/100/impulse":                       {status: http.StatusOK, body: impulseInfoJSON},
	}
	server := setupMockEIServer(t, responses, &trackActualServercalls)
	defer server.Close()

	// arrange
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, _ := edgeimpulse.NewEIClient("fake-key", *serverURL)

	// act
	projectId := 100
	impulseId := 1
	tempDir := t.TempDir()
	result, err := InstallEIModel(context.Background(), nil, &modelsindex.ModelsIndex{}, nil, client, paths.New(tempDir), platform.Platform{BoardName: "unoq"}, projectId, impulseId)

	// assert
	require.NoError(t, err)
	require.Equal(t, "Imola-Model", result.Name)
	require.Equal(t, "edgeimpulse", result.Metadata["source"])
	// The install answers with the model, named by the plain id that also names its
	// directory on disk. The API encodes it when it renders the response.
	require.Equal(t, "ei-model-100-1", result.ID)

	// assert write on disk
	basePath := paths.New(tempDir).Join(result.ID)
	assertModelFileContent(t, basePath.Join("model.eim").String())
	assertAppYamlContent(t, basePath.Join("model.yaml").String())
	modelFileInfo, err := basePath.Join("model.eim").Stat()
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0700), modelFileInfo.Mode().Perm(), "a runner starts the .eim as a program")

	// assert mock calls
	expectedCalls := []string{
		"/api/100",
		"/api/100/deployment/history",
		"/api/100/deployment/history/5/download",
		"/api/100/impulse",
	}
	assertServerCalls(trackActualServercalls, expectedCalls, t)
}

func TestInstallEIModel_VentunoQ_UsesQNNDeviceType(t *testing.T) {
	trackActualServercalls := []string{}

	projectInfoJSON := `{
		"success": true,
		"project": {
			"id": 200,
			"name": "VentunoQ-Model",
			"description": "QNN model for ventunoq",
			"category": "missing-category",
			"lastModified": "2026-02-05T12:00:00Z"
		},
		"impulse": {
			"created": true,
			"configured": true,
			"complete": true
		}
	}`

	buildOnDeviceJSON := `{
		"success": true,
		"id": 77701,
		"deploymentVersion": 1,
		"error": null
	}`

	waitForbuildCompletionJSON := `{
		"success": true,
		"job": {
			"id": 77701,
			"finished": "2026-02-05T18:00:00Z",
			"finishedSuccessful": true,
			"jobType": "build-on-device"
		}
	}`

	responses := map[string]mockResponse{
		"/api/200":                               {status: http.StatusOK, body: projectInfoJSON},
		"/api/200/deployment/history":            {status: http.StatusOK, body: `{"success": true, "deployments": []}`},
		"/api/200/jobs/build-ondevice-model":     {status: http.StatusOK, body: buildOnDeviceJSON},
		"/api/200/jobs/77701/status":             {status: http.StatusOK, body: waitForbuildCompletionJSON},
		"/api/200/deployment/history/1/download": {status: http.StatusOK, body: `fake-binary-data`},
		"/api/200/impulse":                       {status: http.StatusOK, body: impulseInfoJSON},
	}
	server := setupMockEIServer(t, responses, &trackActualServercalls)
	defer server.Close()

	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	client, _ := edgeimpulse.NewEIClient("fake-key", *serverURL)

	projectId := 200
	impulseId := 1
	tempDir := t.TempDir()
	result, err := InstallEIModel(context.Background(), nil, &modelsindex.ModelsIndex{}, nil, client, paths.New(tempDir), platform.Platform{BoardName: "ventunoq"}, projectId, impulseId)

	require.NoError(t, err)
	require.Equal(t, "VentunoQ-Model", result.Name)

	expectedCalls := []string{
		"/api/200",
		"/api/200/deployment/history",
		"/api/200/jobs/build-ondevice-model",
		"/api/200/jobs/77701/status",
		"/api/200/deployment/history/1/download",
		"/api/200/impulse",
	}
	assertServerCalls(trackActualServercalls, expectedCalls, t)
}

func assertServerCalls(actualCalls, expectedCalls []string, t *testing.T) {
	if len(actualCalls) != len(expectedCalls) {
		t.Errorf("Expected %d calls, but got %d", len(expectedCalls), len(actualCalls))
	}

	for i, path := range expectedCalls {
		if i < len(actualCalls) && actualCalls[i] != path {
			t.Errorf("Call %d: expected %s, got %s", i, path, actualCalls[i])
		}
	}
}

func assertModelFileContent(t *testing.T, filename string) {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("failed to read %s: %v", filename, err)
	}

	if !bytes.Contains(data, []byte("fake-binary-data")) {
		t.Errorf("file %s did not contain 'fake-binary-data'", filename)
		t.Logf("Actual content: %s", string(data))
	}
}

func assertAppYamlContent(t *testing.T, yamlFile string) {
	data, err := os.ReadFile(yamlFile)
	require.NoError(t, err)

	var config custommodel.ModelDescriptor
	err = yaml.Unmarshal(data, &config)
	require.NoError(t, err, "Failed to parse YAML")

	require.Equal(t, "ei-model-100-1", config.ID)
	require.Equal(t, "Imola-Model", config.Name)
}

func TestBuildModelInUseMessage(t *testing.T) {
	tests := []struct {
		name       string
		references []string
		runningApp *app.ArduinoApp
		want       string
	}{
		{name: "no references and no running app", want: ""},
		{
			name:       "only references",
			references: []string{"app1", "app2"},
			want:       `The model is referenced by the following apps: "app1, app2".`,
		},
		{
			name:       "only running app",
			runningApp: &app.ArduinoApp{Name: "my-app"},
			want:       `The model is in use by the app: "my-app".`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, buildModelInUseMessage(tt.references, tt.runningApp))
		})
	}
}
