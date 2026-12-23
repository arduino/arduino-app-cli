// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"os"
	"os/user"
	"strconv"
	"strings"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"

	"github.com/goccy/go-yaml"

	"github.com/stretchr/testify/require"
)

var unkownPlatform = platform.Platform{}

func TestProvisionAppWithOverrides(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	tempDirectory := t.TempDir()

	// Define a mock app with bricks that require overrides
	app := app.ArduinoApp{
		Name: "TestApp",
		Descriptor: app.AppDescriptor{
			Bricks: []app.Brick{
				{
					ID:    "arduino:video_object_detection",
					Model: "yolox-object-detection",
					Variables: map[string]string{
						"CUSTOM_MODEL_PATH": "/models/custom/ei/",
					},
				},
				{
					ID: "arduino:web_ui",
				},
			},
		},
		FullPath: paths.New(tempDirectory),
	}
	require.NoError(t, app.ProvisioningStateDir().MkdirAll())
	// Add compose files for the bricks - video object detection
	videoObjectDetectionComposePath := cfg.AssetDir().Join("compose", "arduino", "video_object_detection")
	require.NoError(t, videoObjectDetectionComposePath.MkdirAll())
	composeForVideoObjectDetection := `
version: '3.8'
services:
  ei-video-obj-detection-runner:
    image: arduino/video-object-detection:latest
    ports:
    - "8080:8080"
`
	err := videoObjectDetectionComposePath.Join("brick_compose.yaml").WriteFile([]byte(composeForVideoObjectDetection))
	require.NoError(t, err)

	bricksIndexContent := []byte(`
bricks:
- id: arduino:dbstorage_sqlstore
  name: Database Storage - SQLStore
  description: Simplified database storage layer for Arduino sensor data using SQLite
    local database.
  ports: []
  category: storage
- id: arduino:video_object_detection
  name: Object Detection
  description: "Brick for object detection using a pre-trained model."
  mount_devices_into_container: true
  ports: []
  category: video
  model_name: yolox-object-detection
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/models
    description: path to the custom model directory
  - name: CUSTOM_MODEL_PATH
    default_value: /models/custom/ei/
    description: path to the custom model directory
  - name: EI_OBJ_DETECTION_MODEL
    default_value: /models/ootb/ei/yolo-x-nano.eim
    description: path to the model file`)
	err = cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)

	require.NoError(t, cfg.AssetDir().Join("services").MkdirAll())
	servicesIndex, err := servicesindex.Load(platform.GetPlatform(nil), cfg.AssetDir().Join("services"))
	require.NoError(t, err, "Failed to load services index")

	// Override brick index with custom test content
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.Nil(t, err, "Failed to load bricks index with custom content")
	bricksIndex := loader.Load()

	br, ok := bricksIndex.FindBrickByID("arduino:video_object_detection")
	require.True(t, ok, "Brick arduino:video_object_detection should exist in the index")
	require.NotNil(t, br, "Brick arduino:video_object_detection should not be nil")
	require.Equal(t, "Object Detection", br.Name, "Brick name should match")

	// Run the provision function to generate the main compose file
	env := types.Mapping{
		"FOO": "bar",
	}

	err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, servicesIndex, "app-bricks:python-apps-base:dev-latest", cfg, env, unkownPlatform, true)

	// Validate that the main compose file and overrides are created
	require.NoError(t, err, "Failed to generate main compose file")
	composeFilePath := app.AppComposeTemplateFilePath()
	require.True(t, composeFilePath.Exist(), "Main compose file should exist")
	overridesFilePath := app.AppComposeOverrideTemplateFilePath()
	require.True(t, overridesFilePath.Exist(), "Override compose template should exist")
	overridesContent, err := overridesFilePath.ReadFile()
	require.NoError(t, err)

	type services struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	content := services{}
	err = yaml.Unmarshal(overridesContent, &content)
	require.Nil(t, err, "Failed to unmarshal overrides content")
	require.NotNil(t, content.Services["ei-video-obj-detection-runner"], "Override for ei-video-obj-detection-runner should exist")
	require.Equal(t, "bar", content.Services["ei-video-obj-detection-runner"]["environment"].(map[string]any)["FOO"])
}

// testProjectIncluding is the compose project of an app whose compose file includes
// the given one, which is how provisionComposeVolumes reaches the brick volumes.
func testProjectIncluding(t *testing.T, appPath *paths.Path, composeFile *paths.Path) *types.Project {
	t.Helper()

	testApp := &app.ArduinoApp{Name: "TestApp", FullPath: appPath}
	require.NoError(t, testApp.ProvisioningStateDir().MkdirAll())
	require.NoError(t, testApp.AppComposeFilePath().WriteFile([]byte("name: test-app\ninclude:\n- "+composeFile.String()+"\n")))

	prj, err := loader.LoadWithContext(t.Context(),
		types.ConfigDetails{
			ConfigFiles: []types.ConfigFile{{Filename: testApp.AppComposeFilePath().String()}},
			WorkingDir:  testApp.ProvisioningStateDir().String(),
			Environment: types.NewMapping(os.Environ()),
		},
		loader.WithSkipValidation,
	)
	require.NoError(t, err)
	return prj
}

func TestShareWithGroup(t *testing.T) {
	group, err := user.LookupGroupId(strconv.Itoa(os.Getgid()))
	require.NoError(t, err)

	t.Run("the group can write the directory and what is created in it", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Chmod(dir, 0755))

		require.NoError(t, shareWithGroup(paths.New(dir), group.Name))

		info, err := os.Stat(dir)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0775), info.Mode().Perm(), "the umask does not apply")
		require.NotZero(t, info.Mode()&os.ModeSetgid, "what is created in it keeps the group")
	})

	t.Run("a group the board has not is an error", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Chmod(dir, 0755))

		require.Error(t, shareWithGroup(paths.New(dir), "no-such-group-on-this-board"))

		info, err := os.Stat(dir)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0755), info.Mode().Perm(), "the directory is left as it was")
	})
}

func TestVolumeParser(t *testing.T) {

	t.Run("TestPreProvsionVolumesCustomEnv", func(t *testing.T) {
		tempDirectory := t.TempDir()

		volumesFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${CUSTOM_PATH:-.}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
`
		volumesFromFile := paths.New(tempDirectory).Join("volumes-from.yaml")
		if err := os.WriteFile(volumesFromFile.String(), []byte(volumesFromStrings), 0600); err != nil {
			t.Fatalf("Failed to write volumes from file: %v", err)
		}

		app := &app.ArduinoApp{
			Name:     "TestApp",
			FullPath: paths.New(tempDirectory),
		}
		t.Setenv("CUSTOM_PATH", tempDirectory)

		provisionComposeVolumes(testProjectIncluding(t, paths.New(tempDirectory), volumesFromFile))
		require.True(t, app.FullPath.Join("data").Join("influx-data").Exist(), "Volume directory should exist")
	})

	t.Run("TestPreProvsionVolumesCustomEnvUsingDefault", func(t *testing.T) {
		tempDirectory := t.TempDir()

		volumesFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${CUSTOM_PATH:-@@DEFVALUE@@/customized}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
`
		volumesFromStrings = strings.ReplaceAll(volumesFromStrings, "@@DEFVALUE@@", tempDirectory)

		volumesFromFile := paths.New(tempDirectory).Join("volumes-from.yaml")
		if err := os.WriteFile(volumesFromFile.String(), []byte(volumesFromStrings), 0600); err != nil {
			t.Fatalf("Failed to write volumes from file: %v", err)
		}

		app := &app.ArduinoApp{
			Name:     "TestApp",
			FullPath: paths.New(tempDirectory),
		}
		// No env, use macro default value
		provisionComposeVolumes(testProjectIncluding(t, paths.New(tempDirectory), volumesFromFile))
		require.True(t, app.FullPath.Join("customized").Join("data").Join("influx-data").Exist(), "Volume directory should exist")
	})

	t.Run("TestPreProvsionVolumesWithNestedEnv", func(t *testing.T) {
		tempDirectory := t.TempDir()

		volumesFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${CUSTOM_PATH:-${DEFVALUE}/customized}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
`
		volumesFromFile := paths.New(tempDirectory).Join("volumes-from.yaml")
		if err := os.WriteFile(volumesFromFile.String(), []byte(volumesFromStrings), 0600); err != nil {
			t.Fatalf("Failed to write volumes from file: %v", err)
		}

		app := &app.ArduinoApp{
			Name:     "TestApp",
			FullPath: paths.New(tempDirectory),
		}
		// Use env for nested default value
		t.Setenv("DEFVALUE", tempDirectory)

		provisionComposeVolumes(testProjectIncluding(t, paths.New(tempDirectory), volumesFromFile))
		require.True(t, app.FullPath.Join("customized").Join("data").Join("influx-data").Exist(), "Volume directory should exist")
	})

	t.Run("TestPreProvsionVolumesAsStructure", func(t *testing.T) {
		tempDirectory := t.TempDir()

		volumesFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
    - type: bind
      source: ${APP_HOME:-.}/data/influx-data
      target: /data/influx-data
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
`
		volumesFromFile := paths.New(tempDirectory).Join("volumes-from.yaml")
		if err := os.WriteFile(volumesFromFile.String(), []byte(volumesFromStrings), 0600); err != nil {
			t.Fatalf("Failed to write volumes from file: %v", err)
		}

		app := &app.ArduinoApp{
			Name:     "TestApp",
			FullPath: paths.New(tempDirectory),
		}
		provisionComposeVolumes(testProjectIncluding(t, paths.New(tempDirectory), volumesFromFile))
		require.True(t, app.FullPath.Join("data").Join("influx-data").Exist(), "Volume directory should exist")
	})

	t.Run("TestPreProvsionVolumes", func(t *testing.T) {
		tempDirectory := t.TempDir()

		volumesFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${APP_HOME:-.}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
`
		volumesFromFile := paths.New(tempDirectory).Join("volumes-from.yaml")
		if err := os.WriteFile(volumesFromFile.String(), []byte(volumesFromStrings), 0600); err != nil {
			t.Fatalf("Failed to write volumes from file: %v", err)
		}

		app := &app.ArduinoApp{
			Name:     "TestApp",
			FullPath: paths.New(tempDirectory),
		}
		provisionComposeVolumes(testProjectIncluding(t, paths.New(tempDirectory), volumesFromFile))
		require.True(t, app.FullPath.Join("data").Join("influx-data").Exist(), "Volume directory should exist")
	})

}

func TestProvisionAppWithDependsOn(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	tempDirectory := t.TempDir()
	var env = types.Mapping{}
	type services struct {
		Services map[string]struct {
			Image     string `yaml:"image"`
			DependsOn map[string]struct {
				Condition string `yaml:"condition"`
			} `yaml:"depends_on"`
		} `yaml:"services"`
	}

	bricksIndexContent := []byte(`
bricks:
- id: arduino:dbstorage_tsstore
  name: Database Storage - Time Series Store
  description: Simplified time series database storage layer for Arduino sensor samples
    built on top of InfluxDB.
  ports: []
  category: storage
  variables:
  - name: APP_HOME
    default_value: .`)
	err := cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)

	require.NoError(t, cfg.AssetDir().Join("services").MkdirAll())
	servicesIndex, err := servicesindex.Load(platform.GetPlatform(nil), cfg.AssetDir().Join("services"))
	require.NoError(t, err, "Failed to load services index")

	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.Nil(t, err, "Failed to load bricks index with custom content")
	bricksIndex := loader.Load()
	br, ok := bricksIndex.FindBrickByID("arduino:dbstorage_tsstore")
	require.True(t, ok, "Brick arduino:dbstorage_tsstore should exist in the index")
	require.NotNil(t, br, "Brick arduino:dbstorage_tsstore should not be nil")
	require.Equal(t, "Database Storage - Time Series Store", br.Name, "Brick name should match")

	app := app.ArduinoApp{
		Name: "TestApp",
		Descriptor: app.AppDescriptor{
			Bricks: []app.Brick{
				{
					ID: "arduino:dbstorage_tsstore",
				},
			},
		},
		FullPath: paths.New(tempDirectory),
	}
	require.NoError(t, app.ProvisioningStateDir().MkdirAll())

	t.Run("services with healthcheck", func(t *testing.T) {
		fileComposePath := cfg.AssetDir().Join("compose", "arduino", "dbstorage_tsstore")
		require.NoError(t, fileComposePath.MkdirAll())
		dependsOnFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${APP_HOME:-.}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8086/health"]`
		err := fileComposePath.Join("brick_compose.yaml").WriteFile([]byte(dependsOnFromStrings))
		require.NoError(t, err)

		// Reload index after adding compose file.
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()

		// Run the provision function to generate the main compose file
		err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, servicesIndex, "app-bricks:python-apps-base:dev-latest", cfg, env, unkownPlatform, true)
		require.NoError(t, err, "Failed to generate main compose file")
		composeFilePath := app.AppComposeTemplateFilePath()
		require.True(t, composeFilePath.Exist(), "Main compose file should exist")

		// Open main compose file and check for the expected depends_on with service_healthy
		mainComposeFileContent, err := composeFilePath.ReadFile()
		require.Nil(t, err, "Failed to read compose file")
		var content services
		err = yaml.Unmarshal(mainComposeFileContent, &content)
		require.Nil(t, err, "Failed to unmarshal overrides content")
		exp := services{
			Services: map[string]struct {
				Image     string `yaml:"image"`
				DependsOn map[string]struct {
					Condition string `yaml:"condition"`
				} `yaml:"depends_on"`
			}{
				"main": {
					Image: "app-bricks:python-apps-base:dev-latest",
					DependsOn: map[string]struct {
						Condition string `yaml:"condition"`
					}{
						"dbstorage-influx": {
							Condition: "service_healthy",
						},
					},
				},
			},
		}
		require.Equal(t, exp.Services["main"], content.Services["main"], "Main compose content should match the expected structure")
	})

	t.Run("services without healthcheck", func(t *testing.T) {
		fileComposePath := cfg.AssetDir().Join("compose", "arduino", "dbstorage_tsstore")
		require.NoError(t, fileComposePath.MkdirAll())
		dependsOnFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${APP_HOME:-.}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup`
		err = fileComposePath.Join("brick_compose.yaml").WriteFile([]byte(dependsOnFromStrings))
		require.NoError(t, err)

		// Reload index after adding compose file.
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()

		// Run the provision function to generate the main compose file
		err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, servicesIndex, "app-bricks:python-apps-base:dev-latest", cfg, env, unkownPlatform, true)
		require.NoError(t, err, "Failed to generate main compose file")
		composeFilePath := app.AppComposeTemplateFilePath()
		require.True(t, composeFilePath.Exist(), "Main compose file should exist")

		// Open main compose file and check for the expected depends_on with service_started
		mainComposeFileContent, err := composeFilePath.ReadFile()
		require.Nil(t, err, "Failed to read compose file")
		var content services
		err = yaml.Unmarshal(mainComposeFileContent, &content)
		require.Nil(t, err, "Failed to unmarshal overrides content")
		exp := services{
			Services: map[string]struct {
				Image     string `yaml:"image"`
				DependsOn map[string]struct {
					Condition string `yaml:"condition"`
				} `yaml:"depends_on"`
			}{
				"main": {
					Image: "app-bricks:python-apps-base:dev-latest",
					DependsOn: map[string]struct {
						Condition string `yaml:"condition"`
					}{
						"dbstorage-influx": {
							Condition: "service_started",
						},
					},
				},
			},
		}
		require.Equal(t, exp.Services["main"], content.Services["main"], "Main compose content should match the expected structure")
	})
}

func TestProvisionAppComposeOverridesFile(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	tempDirectory := t.TempDir()
	var env = types.Mapping{}
	type services struct {
		Services map[string]struct {
			User      *string `yaml:"user"`
			Image     string  `yaml:"image"`
			DependsOn map[string]struct {
				Condition string `yaml:"condition"`
			} `yaml:"depends_on"`
		} `yaml:"services"`
	}

	bricksIndexContent := []byte(`
bricks:
- id: arduino:dbstorage_tsstore
  name: Database Storage - Time Series Store
  description: Simplified time series database storage layer for Arduino sensor samples
    built on top of InfluxDB.
  ports: []
  category: storage
  variables:
  - name: APP_HOME
    default_value: .`)
	err := cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)

	require.NoError(t, cfg.AssetDir().Join("services").MkdirAll())
	servicesIndex, err := servicesindex.Load(platform.GetPlatform(nil), cfg.AssetDir().Join("services"))
	require.NoError(t, err, "Failed to load services index")

	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.Nil(t, err, "Failed to load bricks index with custom content")
	bricksIndex := loader.Load()
	br, ok := bricksIndex.FindBrickByID("arduino:dbstorage_tsstore")
	require.True(t, ok, "Brick arduino:dbstorage_tsstore should exist in the index")
	require.NotNil(t, br, "Brick arduino:dbstorage_tsstore should not be nil")
	require.Equal(t, "Database Storage - Time Series Store", br.Name, "Brick name should match")

	app := app.ArduinoApp{
		Name: "TestApp",
		Descriptor: app.AppDescriptor{
			Bricks: []app.Brick{
				{
					ID: "arduino:dbstorage_tsstore",
				},
			},
		},
		FullPath: paths.New(tempDirectory),
	}
	require.NoError(t, app.ProvisioningStateDir().MkdirAll())

	t.Run("services with user override", func(t *testing.T) {
		fileComposePath := cfg.AssetDir().Join("compose", "arduino", "dbstorage_tsstore")
		require.NoError(t, fileComposePath.MkdirAll())
		dependsOnFromStrings := `
services:
  dbstorage-influx:
    image: influxdb:2.7
    user: 0:0
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${APP_HOME:-.}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8086/health"]
  dbstorage-influx-2:
    image: influxdb:2.7
    ports:
      - "${BIND_ADDRESS:-127.0.0.1}:${BIND_PORT:-8086}:8086"
    volumes:
      - "${APP_HOME:-.}/data/influx-data:/var/lib/influxdb2"
    environment:
      DOCKER_INFLUXDB_INIT_MODE: setup
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8086/health"]`
		serviceComposeFilePath := fileComposePath.Join("brick_compose.yaml")
		err := serviceComposeFilePath.WriteFile([]byte(dependsOnFromStrings))
		require.NoError(t, err)

		// Run the provision function to generate the main compose file
		err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, servicesIndex, "app-bricks:python-apps-base:dev-latest", cfg, env, unkownPlatform, true)
		require.NoError(t, err, "Failed to generate main compose file")
		composeFilePath := app.AppComposeTemplateFilePath()
		require.True(t, composeFilePath.Exist(), "Main compose file should exist")

		// Extract services from the compose file to prepare override generation
		svcInfo, err := extractServicesFromComposeFile(serviceComposeFilePath)
		require.NoError(t, err)

		user := "1000:1000"

		// Generate the overrides of the included services
		overrides, err := yaml.Marshal(map[string]any{
			"services": servicesOverrides(svcInfo, user, env, nil, []string{"dialout"}),
		})
		require.NoError(t, err)
		var content services
		err = yaml.Unmarshal(overrides, &content)
		require.NoError(t, err)
		for svcName, svc := range content.Services {
			if svcName != "dbstorage-influx" {
				require.NotNil(t, svc.User, "User override should be present for dbstorage-influx-2")
				require.Equal(t, user, *svc.User, "User override should match the expected value for dbstorage-influx-2")
			} else {
				require.Nil(t, svc.User, "User override should not be present for dbstorage-influx")
			}
		}
	})

}

func TestProvisionAppWithServices(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	tempDirectory := t.TempDir()

	// Define a mock app with bricks that require overrides
	app := app.ArduinoApp{
		Name: "TestApp",
		Descriptor: app.AppDescriptor{
			Bricks: []app.Brick{
				{
					ID: "arduino:video_object_detection",
				},
			},
		},
		FullPath: paths.New(tempDirectory),
	}
	require.NoError(t, app.ProvisioningStateDir().MkdirAll())
	// Add compose files for the bricks - video object detection
	videoObjectDetectionPath := cfg.AssetDir().Join("services", "arduino", "video_object_detection")
	require.NoError(t, videoObjectDetectionPath.MkdirAll())
	composeForVideoObjectDetection := `
version: '3.8'
services:
  ei-video-obj-detection-runner:
    image: arduino/video-object-detection:latest
    ports:
    - "8080:8080"
`
	err := videoObjectDetectionPath.Join("service_compose.yaml").WriteFile([]byte(composeForVideoObjectDetection))
	require.NoError(t, err)

	configForVideoObjectDetection := `
service_id: arduino:foo
name: Foo Service
description: |
  This is a sample Foo service used for testing purposes.
category: test
supported_boards: ["foobar"]
`
	err = videoObjectDetectionPath.Join("service_config.yaml").WriteFile([]byte(configForVideoObjectDetection))
	require.NoError(t, err)

	bricksIndexContent := []byte(`
bricks:
- id: arduino:video_object_detection
  name: Object Detection
  description: "Brick for object detection using a pre-trained model."
  ports: []
  category: video
  requires_services: ["arduino:foo"]`)
	err = cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)
	servicesIndex, err := servicesindex.Load(platform.GetPlatform(nil), cfg.AssetDir().Join("services"))
	require.NoError(t, err, "Failed to load services index")

	// Override brick index with custom test content
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.Nil(t, err, "Failed to load bricks index with custom content")
	bricksIndex := loader.Load()

	br, ok := bricksIndex.FindBrickByID("arduino:video_object_detection")
	require.True(t, ok, "Brick arduino:video_object_detection should exist in the index")
	require.NotNil(t, br, "Brick arduino:video_object_detection should not be nil")
	require.Equal(t, "Object Detection", br.Name, "Brick name should match")

	service, ok := servicesIndex.FindServiceByID("arduino:foo")
	require.True(t, ok, "Service arduino:foo should exist in the index")
	require.NotNil(t, service, "Service arduino:foo should not be nil")
	compose, ok := service.GetComposeFile()
	require.True(t, ok, "Service arduino:foo should have a compose file")
	require.Equal(t, videoObjectDetectionPath.Join("service_compose.yaml").String(), compose.String())

	// Run the provision function to generate the main compose file
	env := types.Mapping{
		"FOO": "bar",
	}

	err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, servicesIndex, "app-bricks:python-apps-base:dev-latest", cfg, env, unkownPlatform, true)

	// Validate that the main compose file and overrides are created
	require.NoError(t, err, "Failed to generate main compose file")
	composeFilePath := app.AppComposeTemplateFilePath()
	require.True(t, composeFilePath.Exist(), "Main compose file should exist")
	overridesFilePath := app.AppComposeOverrideTemplateFilePath()
	require.True(t, overridesFilePath.Exist(), "Override compose template should exist")
	overridesContent, err := overridesFilePath.ReadFile()
	require.NoError(t, err)

	type services struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	content := services{}
	err = yaml.Unmarshal(overridesContent, &content)
	require.Nil(t, err, "Failed to unmarshal overrides content")
	require.NotNil(t, content.Services["ei-video-obj-detection-runner"], "Override for ei-video-obj-detection-runner should exist")
	require.Equal(t, "bar", content.Services["ei-video-obj-detection-runner"]["environment"].(map[string]any)["FOO"])
}

func TestTheMainServiceRunsTheAppUnderTheLauncher(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	app := app.ArduinoApp{Name: "TestApp", FullPath: paths.New(t.TempDir())}
	require.NoError(t, app.ProvisioningStateDir().MkdirAll())
	require.NoError(t, cfg.AssetDir().Join("bricks-list.yaml").WriteFile([]byte("bricks: []\n")))
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.NoError(t, err)
	bricksIndex := loader.Load()

	err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, &servicesindex.ServicesIndex{}, "app-bricks:python-apps-base:dev-latest", cfg, types.Mapping{}, unkownPlatform, true)
	require.NoError(t, err)

	composed, err := app.AppComposeTemplateFilePath().ReadFile()
	require.NoError(t, err)
	var content struct {
		Services map[string]struct {
			Entrypoint string            `yaml:"entrypoint"`
			Command    []string          `yaml:"command"`
			Labels     map[string]string `yaml:"labels"`
			Volumes    []any             `yaml:"volumes"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal(composed, &content))
	main := content.Services["main"]
	require.Equal(t, "/run.sh", main.Entrypoint)
	require.Equal(t, []string{"launch"}, main.Command, "an image without the launcher takes it as a plain start")
	require.Equal(t, "true", main.Labels[DockerAppLauncherLabel])
	require.Contains(t, main.Volumes, map[string]any{"type": "bind", "source": appRuntimeDirRef, "target": launcherSocketDir}, "where the launcher binds its socket")
}

func TestTheMainServicePortsAreSorted(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	app := app.ArduinoApp{Name: "TestApp", FullPath: paths.New(t.TempDir())}
	app.Descriptor.Ports = []int{9000, 80, 7000, 1234, 5000}
	require.NoError(t, app.ProvisioningStateDir().MkdirAll())
	require.NoError(t, cfg.AssetDir().Join("bricks-list.yaml").WriteFile([]byte("bricks: []\n")))
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.NoError(t, err)
	bricksIndex := loader.Load()

	err = generateComposeTemplate(&app, app.ProvisioningStateDir(), bricksIndex, &servicesindex.ServicesIndex{}, "app-bricks:python-apps-base:dev-latest", cfg, types.Mapping{}, unkownPlatform, true)
	require.NoError(t, err)

	composed, err := app.AppComposeTemplateFilePath().ReadFile()
	require.NoError(t, err)
	var content struct {
		Services map[string]struct {
			Ports []string `yaml:"ports"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal(composed, &content))
	require.Equal(t, []string{"1234:1234", "5000:5000", "7000:7000", "80:80", "9000:9000"}, content.Services["main"].Ports, "compose recreates the container when the order changes")
}

func TestAReleaseRunsItsAppWithoutTheLauncher(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	staged := app.ArduinoApp{Name: "TestApp", FullPath: paths.New(t.TempDir())}
	prebuildDir := paths.New(t.TempDir())
	require.NoError(t, cfg.AssetDir().Join("bricks-list.yaml").WriteFile([]byte("bricks: []\n")))
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), cfg.AssetDir(), nil, nil)
	require.NoError(t, err)
	bricksIndex := loader.Load()

	provisioner := &Provision{pythonImage: "app-bricks:python-apps-base:dev-latest"}
	require.NoError(t, provisioner.ResolveRelease(&staged, prebuildDir, bricksIndex, &servicesindex.ServicesIndex{}, cfg, types.Mapping{}, unkownPlatform))

	frozen, err := prebuildDir.Join(staged.AppComposeTemplateFilePath().Base()).ReadFile()
	require.NoError(t, err)
	var content struct {
		Services map[string]struct {
			Entrypoint string            `yaml:"entrypoint"`
			Command    []string          `yaml:"command"`
			Labels     map[string]string `yaml:"labels"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal(frozen, &content))
	main := content.Services["main"]
	require.Equal(t, "/run.sh", main.Entrypoint)
	require.Empty(t, main.Command, "run.sh runs the app as the first process of the container")
	require.NotContains(t, main.Labels, DockerAppLauncherLabel)
	require.NotContains(t, string(frozen), appRuntimeDirRef, "nothing an older daemon cannot answer")
}
