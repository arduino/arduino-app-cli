// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"os"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppParser(t *testing.T) {
	// Test a simple app descriptor file
	appPath := paths.New("testdata", "app.yaml")
	app, err := ParseDescriptorFile(appPath)
	require.NoError(t, err)

	require.Equal(t, app.Name, "Image detection with UI")
	require.Equal(t, app.Ports[0], 7860)

	brick1 := Brick{
		ID:    "arduino:object_detection",
		Model: "vision/yolo11",
		Variables: map[string]string{
			"MY_NUMBER_VARIABLE": "8080",
			"MY_STRING_VARIABLE": "a-string-value",
		},
	}
	require.Contains(t, app.Bricks, brick1)

	// Test a more complex app descriptor file, with additional bricks
	appPath = paths.New("testdata", "complex-app.yaml")
	app, err = ParseDescriptorFile(appPath)
	require.NoError(t, err)

	require.Equal(t, app.Name, "Complex app")
	require.Contains(t, app.Ports, 7860, 8080)

	wantBricks := []Brick{
		{
			ID:    "arduino:object_detection",
			Model: "an-ai-model/yolosuper",
			Variables: map[string]string{
				"MY_FIRST_VARIABLE":  "a-first-value",
				"MY_SECOND_VARIABLE": "8080",
			},
		},
		{
			ID: "arduino:not_found",
		},
		{
			ID: "arduino:simple_string",
		},
	}

	require.Equal(t, wantBricks, app.Bricks)

	// Test a case that should fail.
	appPath = paths.New("testdata", "wrong-app.yaml")
	app, err = ParseDescriptorFile(appPath)
	require.Error(t, err)
}

func TestIsSingleEmoji(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"😃", true},
		{"👩🏼‍🚀", true},
		{"😃😃", false},
		{"not", false},
		{"", false},
		{"👩🏼‍🚀👩🏼‍🚀", false},
		{"👩🏼‍🚀n", false},
		{"n👩🏼‍🚀", false},
		{"👩🏼‍🚀😃", false},
		{"⚡", true},
		{"⚡️", true}, // High Voltage + Varinat Selector 16 (ref: https://en.wikipedia.org/wiki/Variation_Selectors_(Unicode_block))
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			result := isSingleEmoji(test.input)
			require.Equal(t, test.expected, result, "Input: %s", test.input)
		})
	}
}

func TestArduinoApp_Load(t *testing.T) {
	tempDir := t.TempDir()
	err := paths.New(tempDir).MkdirAll()
	require.NoError(t, err)

	// Create minimal setup
	err = paths.New(tempDir, "python").MkdirAll()
	require.NoError(t, err)
	err = os.WriteFile(paths.New(tempDir, "python", "main.py").String(), []byte("print('Hello World')"), 0o600)
	require.NoError(t, err)
	// Create a valid app.yaml file
	appYaml := paths.New(tempDir, "app.yaml")

	appDescriptor := `name: Test App
bricks:
  - arduino:object_detection:
      model: yolox-object-detection
      variables:
        "EI_OBJ_DETECTION_MODEL": "/home/arduino/.arduino-bricks/models/face-det.eim"
`

	err = os.WriteFile(appYaml.String(), []byte(appDescriptor), 0o600)
	require.NoError(t, err)

	app, err := Load(paths.New(tempDir))
	require.NoError(t, err)
	require.Equal(t, "Test App", app.Name)
	require.Equal(t, 1, len(app.Descriptor.Bricks))
	require.Equal(t, "arduino:object_detection", app.Descriptor.Bricks[0].ID)
	require.Equal(t, "yolox-object-detection", app.Descriptor.Bricks[0].Model)
	require.Equal(t, "/home/arduino/.arduino-bricks/models/face-det.eim", app.Descriptor.Bricks[0].Variables["EI_OBJ_DETECTION_MODEL"])
}

func TestAppParser_Devices(t *testing.T) {
	dir := t.TempDir()
	appYaml := paths.New(dir, "app.yaml")
	content := `
name: Test App With devices
bricks:
  - arduino:video_object_detection:
      devices:
        - my-dev-1
        - my-dev-2
`
	require.NoError(t, os.WriteFile(appYaml.String(), []byte(content), 0o600))

	desc, err := ParseDescriptorFile(appYaml)
	require.NoError(t, err)
	require.Equal(t, 1, len(desc.Bricks))
	require.Equal(t, []string{"my-dev-1", "my-dev-2"}, desc.Bricks[0].Devices)
}

func TestAppParser_BrickVersion(t *testing.T) {
	parse := func(t *testing.T, bricks string) ([]Brick, error) {
		appYaml := paths.New(t.TempDir(), "app.yaml")
		require.NoError(t, appYaml.WriteFile([]byte("name: App\nbricks:\n"+bricks)))
		desc, err := ParseDescriptorFile(appYaml)
		if err != nil {
			return nil, err
		}
		return desc.Bricks, nil
	}

	t.Run("pinned and unpinned", func(t *testing.T) {
		bricks, err := parse(t, `
  - acme:camera:
      version: 1.2.0
  - acme:noop
  - acme:hello:
      model: my-model
      version: 1.0.0
`)
		require.NoError(t, err)
		require.Equal(t, []Brick{
			{ID: "acme:camera", Version: "1.2.0"},
			{ID: "acme:noop"},
			{ID: "acme:hello", Version: "1.0.0", Model: "my-model"},
		}, bricks)
	})

	t.Run("backward compatibility", func(t *testing.T) {
		bricks, err := parse(t, `
  - acme:camera (1.2.0)
  - acme:noop
  - acme:hello:
      model: my-model
      version: 1.0.0
  - acme:hello2 (1.0.0):
      model: my-model
`)
		require.NoError(t, err)
		require.Equal(t, []Brick{
			{ID: "acme:camera", Version: "1.2.0"},
			{ID: "acme:noop"},
			{ID: "acme:hello", Version: "1.0.0", Model: "my-model"},
			{ID: "acme:hello2", Version: "1.0.0", Model: "my-model"},
		}, bricks)
	})

	for _, ref := range []string{"acme:camera ()", "acme:camera (latest)", "acme:camera (1.2.0.1)"} {
		t.Run("invalid "+ref, func(t *testing.T) {
			_, err := parse(t, "  - "+ref+"\n")
			require.ErrorContains(t, err, "invalid version")
		})
	}

	t.Run("version is written back", func(t *testing.T) {
		out, err := yaml.Marshal(AppDescriptor{Name: "App", Bricks: []Brick{
			{ID: "acme:camera", Version: "1.2.0"},
			{ID: "acme:noop"},
		}})
		require.NoError(t, err)
		appYaml := paths.New(t.TempDir(), "app.yaml")
		require.NoError(t, appYaml.WriteFile(out))
		desc, err := ParseDescriptorFile(appYaml)
		require.NoError(t, err)
		require.Equal(t, []Brick{{ID: "acme:camera", Version: "1.2.0"}, {ID: "acme:noop"}}, desc.Bricks)
	})
}

func TestAppDescriptor_MarshalYAML(t *testing.T) {
	tests := []struct {
		name          string
		appDescriptor AppDescriptor
		want          string
		wantErr       bool
	}{
		{
			name: "a bit of everything",
			appDescriptor: AppDescriptor{
				Name:        "Name",
				Description: "Description",
				Ports:       []int{1000},
				Bricks: []Brick{
					{
						ID:      "id1",
						Version: "1.0.2",
						Model:   "model1",
						Variables: map[string]string{
							"var1": "val1",
						},
						Devices: []string{
							"device1",
						},
					},
				},
				Icon: "🖥️",
				RequiredDevices: []string{
					"requiredDevice1",
				},
			},
			want: `name: Name
description: Description
ports:
- 1000
bricks:
- id1:
    version: 1.0.2
    model: model1
    variables:
      var1: val1
    devices:
    - device1
icon: 🖥️
required_devices:
- requiredDevice1
`,
			wantErr: false,
		},
		{
			name: "bricks with and without version",
			appDescriptor: AppDescriptor{
				Name: "Name",
				Bricks: []Brick{
					{
						ID:      "id1",
						Version: "1.0.2",
					},
					{
						ID: "arduino:id2",
					},
				},
			},
			want: `name: Name
description: ""
ports: []
bricks:
- id1:
    version: 1.0.2
- arduino:id2
`,
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotErr := yaml.Marshal(tt.appDescriptor)
			if tt.wantErr {
				assert.Error(t, gotErr)
				return
			}

			assert.NoError(t, gotErr)
			assert.Equal(t, tt.want, string(got))
		})
	}
}

func TestAppDescriptor_UnmarshalYAML(t *testing.T) {
	tests := []struct {
		name     string
		fileBody string
		want     AppDescriptor
		wantErr  bool
	}{
		{
			name: "a bit of everything",
			fileBody: `name: Name
description: Description
ports:
- 1000
bricks:
- id1:
    version: 1.0.2
    model: model1
    variables:
      var1: val1
    devices:
    - device1
icon: 🖥️
required_devices:
- requiredDevice1
`,
			want: AppDescriptor{
				Name:        "Name",
				Description: "Description",
				Ports:       []int{1000},
				Bricks: []Brick{
					{
						ID:      "id1",
						Version: "1.0.2",
						Model:   "model1",
						Variables: map[string]string{
							"var1": "val1",
						},
						Devices: []string{
							"device1",
						},
					},
				},
				Icon: "🖥️",
				RequiredDevices: []string{
					"requiredDevice1",
				},
			},
			wantErr: false,
		},
		{
			name: "deprecated brick versions",
			fileBody: `name: Name
description: ""
ports: []
bricks:
- id1:
    version: 1.0.2
- arduino:id2 (1.2.3)
- arduino:no-version
- arduino:old-version-and-model (1.2.3):
    model: model1
`,
			want: AppDescriptor{
				Name:  "Name",
				Ports: []int{},
				Bricks: []Brick{
					{
						ID:      "id1",
						Version: "1.0.2",
					},
					{
						ID:      "arduino:id2",
						Version: "1.2.3",
					},
					{
						ID: "arduino:no-version",
					},
					{
						ID:      "arduino:old-version-and-model",
						Version: "1.2.3",
						Model:   "model1",
					},
				},
			},
			wantErr: false,
		},
		{
			name: "a brick item with no key",
			fileBody: `name: Name
bricks:
- {}
`,
			wantErr: true,
		},
		{
			name: "a brick item with more than one key",
			fileBody: `name: Name
bricks:
- acme:a:
    version: 1.0.0
  acme:b:
    version: 2.0.0
`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got AppDescriptor
			gotErr := yaml.Unmarshal([]byte(tt.fileBody), &got)
			if tt.wantErr {
				assert.Error(t, gotErr)
				return
			}

			assert.NoError(t, gotErr)
			assert.Equal(t, tt.want, got)
		})
	}
}
