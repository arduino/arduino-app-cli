// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bug.st/f"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/peripherals"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

func TestGenerateBricksIndexFromFile(t *testing.T) {
	yamlContent := `
bricks:
- id: arduino:basic
  name: i-am-a-basic-brick
  description: i am a basic brick with only id, name and description
  category: "Image"
- id: arduino:with-ports
  ports:
  - 7000
  - 8000
- id: arduino:with-model-variables
  model_name: mobilenet-image-classification
  variables:
  - name: FIRST_VARIABLE
    default_value: default-value-for-first-variable
    description: description for the first variable
  - name: SECOND_VARIABLE
    description: description for the second variable
- id: arduino:with-model-name
  model_name: mobilenet-image-classification
- id: arduino:with-model-by-boards
  model_by_boards:
  - platform: ventunoq
    model: mobilenet-image-classification
- id: arduino:missing-model
- id: arduino:with-hidden-variables
  variables:
    - name: HIDDEN_VARIABLE
      default_value: a_hidden_value
      description: this variable is hidden
      hidden: true
    - name: VISIBLE_VARIABLE
      default_value: a_visible_value
      description: this variable is visible because 'hidden' is set to false
      hidden: false
    - name: VISIBLE_VARIABLE_IF_MISSING_HIDDEN
      default_value: another_visible_value
      description: this variable is visiable because 'hidden' field is missing
      hidden: false

`
	assetDir := paths.TempDir()
	err := assetDir.Join("bricks-list.yaml").WriteFile([]byte(yamlContent))
	require.NoError(t, err)

	loader, err := NewLoader(platform.Platform{BoardName: "ventunoq"}, assetDir, nil, nil)
	require.NoError(t, err)
	index := loader.Load()

	brickBasi, found := index.FindBrickByID("arduino:basic")
	require.True(t, found)
	require.Equal(t, "arduino:basic", brickBasi.ID)
	require.Equal(t, "i-am-a-basic-brick", brickBasi.Name)
	require.Equal(t, "i am a basic brick with only id, name and description", brickBasi.Description)
	require.Equal(t, "Image", brickBasi.Category)

	// Check if ports are correctly set
	bWithPorts, found := index.FindBrickByID("arduino:with-ports")
	require.True(t, found)
	require.Equal(t, []string{"7000", "8000"}, bWithPorts.Ports)

	// Check if variables are correctly set
	bWithVariables, found := index.FindBrickByID("arduino:with-model-variables")
	require.True(t, found)
	require.Equal(t, "mobilenet-image-classification", bWithVariables.ModelName)
	require.Len(t, bWithVariables.Variables, 2)
	require.Equal(t, "FIRST_VARIABLE", bWithVariables.Variables[0].Name)
	require.Equal(t, "default-value-for-first-variable", bWithVariables.Variables[0].DefaultValue)
	require.Equal(t, "description for the first variable", bWithVariables.Variables[0].Description)
	require.False(t, bWithVariables.Variables[0].IsRequired())
	require.Equal(t, "SECOND_VARIABLE", bWithVariables.Variables[1].Name)
	require.Equal(t, "", bWithVariables.Variables[1].DefaultValue)
	require.Equal(t, "description for the second variable", bWithVariables.Variables[1].Description)
	require.True(t, bWithVariables.Variables[1].IsRequired())

	bRequireModel, found := index.FindBrickByID("arduino:with-model-name")
	require.True(t, found)
	require.True(t, bRequireModel.RequireModel)

	bNoRequireModel, found := index.FindBrickByID("arduino:missing-model")
	require.True(t, found)
	require.False(t, bNoRequireModel.RequireModel)

	loader, err = NewLoader(platform.Platform{BoardName: "ventunoq"}, assetDir, nil, nil)
	require.NoError(t, err)
	indexVentuno := loader.Load()
	brickVentuno, found := indexVentuno.FindBrickByID("arduino:with-model-by-boards")
	require.True(t, found)
	require.True(t, brickVentuno.RequireModel)

	loader, err = NewLoader(platform.Platform{BoardName: "unoq"}, assetDir, nil, nil)
	require.NoError(t, err)
	indexUnoQ := loader.Load()
	brickUno, found := indexUnoQ.FindBrickByID("arduino:with-model-by-boards")
	require.True(t, found)
	require.False(t, brickUno.RequireModel)

	withHidden, found := index.FindBrickByID("arduino:with-hidden-variables")
	require.True(t, found)
	require.Equal(t, "HIDDEN_VARIABLE", withHidden.Variables[0].Name)
	require.True(t, withHidden.Variables[0].Hidden)
	require.Equal(t, "VISIBLE_VARIABLE", withHidden.Variables[1].Name)
	require.False(t, withHidden.Variables[1].Hidden)
	require.Equal(t, "VISIBLE_VARIABLE_IF_MISSING_HIDDEN", withHidden.Variables[2].Name)
	require.False(t, withHidden.Variables[2].Hidden)
}

func TestBricksIndexYAMLFormats(t *testing.T) {
	testCases := []struct {
		name           string
		yamlContent    string
		expectedError  string
		expectedBricks []Brick
	}{
		{
			// TODO: add a validator fo the bricks-list to validate the field
			name:           "missing bricks field does not cuase error",
			yamlContent:    `other_field: value`,
			expectedBricks: nil,
		},
		{
			name: "bad YAML format invalid indentation",
			yamlContent: `bricks:
		- id: arduino:test_brick
		name: Test Brick
		  description: A test brick`,
			expectedError: "found character '\t' that cannot start any token",
		},
		{
			name:           "empty bricks",
			yamlContent:    `bricks: []`,
			expectedBricks: []Brick{},
		},
		{
			name: "bad YAML format unclosed quotes",
			yamlContent: `bricks:
- id: "arduino:test_brick
  name: Test Brick
  description: A test brick`,
			expectedError: "could not find end character of double-quoted text",
		},
		{
			name: "bad YAML format missing colon",
			yamlContent: `bricks:
- id arduino:test_brick
  name: Test Brick`,
			expectedError: "unexpected key name",
		},
		{
			name: "bad YAML format invalid syntax",
			yamlContent: `bricks:
- id: arduino:test_brick
  name: Test Brick
  description: A test brick
  ports: [7000,`,
			expectedError: "sequence end token ']' not found",
		},
		{
			name:          "bad YAML format tab characters",
			yamlContent:   "bricks:\n\t- id: arduino:test_brick\n\t  name: Test Brick",
			expectedError: "found character '\t' that cannot start any token",
		},
		{
			name: "simple brick",
			yamlContent: `bricks:
- id: arduino:simple_brick
  name: Test Brick
  description: A test brick
`,
			expectedBricks: []Brick{
				{
					ID:                        "arduino:simple_brick",
					Namespace:                 "arduino",
					Name:                      "Test Brick",
					Description:               "A test brick",
					Category:                  "",
					RequiresDisplay:           "",
					RequiredDevices:           nil,
					Variables:                 nil,
					Ports:                     nil,
					ModelName:                 "",
					MountDevicesIntoContainer: false,
				},
			},
		},
		{
			name: "valid YAML with complex variables",
			yamlContent: `bricks:
- id: arduino:complex_brick
  name: Complex Brick
  description: A complex test brick
  category: storage
  mount_devices_into_container: true
  model_name: a-complex-model
  required_devices:
  - camera
  ports:
  - 7000
  - 8080
  variables:
  - name: REQUIRED_VAR
    default_value: ""
    description: A required variable
  - name: OPTIONAL_VAR
    default_value: "default_value"
    description: An optional variable`,
			expectedBricks: []Brick{
				{
					ID:                        "arduino:complex_brick",
					Namespace:                 "arduino",
					Name:                      "Complex Brick",
					Description:               "A complex test brick",
					Category:                  "storage",
					RequiresDisplay:           "",
					RequireModel:              true,
					RequiredDevices:           []peripherals.DeviceClass{peripherals.CameraClass},
					MountDevicesIntoContainer: true,
					Variables: []BrickVariable{
						{
							Name:         "REQUIRED_VAR",
							DefaultValue: "",
							Description:  "A required variable",
						},
						{
							Name:         "OPTIONAL_VAR",
							DefaultValue: "default_value",
							Description:  "An optional variable",
						},
					},
					Ports:     []string{"7000", "8080"},
					ModelName: "a-complex-model",
				},
			},
		},
		{
			name: "requires_services as plain string list",
			yamlContent: `bricks:
- id: arduino:simple_brick
  name: Test Brick
  description: A test brick
  requires_services:
  - arduino:genie_audio
  - arduino:other_service
`,
			expectedBricks: []Brick{
				{
					ID:          "arduino:simple_brick",
					Namespace:   "arduino",
					Name:        "Test Brick",
					Description: "A test brick",
					RequiresServices: []RequiresService{
						{ID: "arduino:genie_audio"},
						{ID: "arduino:other_service"},
					},
				},
			},
		},
		{
			name: "requires_services as struct list with when condition",
			yamlContent: `bricks:
- id: arduino:simple_brick
  name: Test Brick
  description: A test brick
  requires_services:
  - id: arduino:genie
    when:
      model: genie:*
  - id: arduino:llamacpp_npu
    when:
      model: llamacpp:*
`,
			expectedBricks: []Brick{
				{
					ID:          "arduino:simple_brick",
					Namespace:   "arduino",
					Name:        "Test Brick",
					Description: "A test brick",
					RequiresServices: []RequiresService{
						{ID: "arduino:genie", When: &RequiresServiceMatch{Model: new("genie:*")}},
						{ID: "arduino:llamacpp_npu", When: &RequiresServiceMatch{Model: new("llamacpp:*")}},
					},
				},
			},
		},
		{
			name: "ai_frameworks_compatibility as a list",
			yamlContent: `bricks:
- id: arduino:brick_with_frameworks
  name: Brick With Frameworks
  description: A brick compatible with more than one framework
  ai_frameworks_compatibility:
  - genie
  - llamacpp
`,
			expectedBricks: []Brick{
				{
					ID:                        "arduino:brick_with_frameworks",
					Namespace:                 "arduino",
					Name:                      "Brick With Frameworks",
					Description:               "A brick compatible with more than one framework",
					AIFrameworksCompatibility: []string{"genie", "llamacpp"},
				},
			},
		},
		{
			name: "model_by_boards with platform and model fields",
			yamlContent: `bricks:
- id: arduino:brick_with_model_by_boards
  name: Brick With Model By Boards
  description: A brick with model_by_boards
  model_name: default-model
  model_by_boards:
  - platform: ventunoq
    model: ventunoq-model
  - platform: portenta
    model: portenta-model
`,
			expectedBricks: []Brick{
				{
					ID:           "arduino:brick_with_model_by_boards",
					Namespace:    "arduino",
					Name:         "Brick With Model By Boards",
					Description:  "A brick with model_by_boards",
					ModelName:    "default-model",
					RequireModel: true,
					ModelByBoard: []ModelsBoard{
						{Platform: "ventunoq", Model: "ventunoq-model"},
						{Platform: "portenta", Model: "portenta-model"},
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()
			brickIndex := paths.New(tempDir, "bricks-list.yaml")
			err := os.WriteFile(brickIndex.String(), []byte(tc.yamlContent), 0600)
			require.NoError(t, err)

			loader, err := NewLoader(platform.GetPlatform(nil), paths.New(tempDir), nil, nil)
			if tc.expectedError != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.expectedError)
			} else {
				require.NoError(t, err)
				assert.Empty(t, cmp.Diff(loader.Load().BuiltInBricks, tc.expectedBricks, cmpopts.IgnoreFields(Brick{}, "FullPath", "Source", "ComposeFile", "ReadmeFile", "ExamplesPath", "DocsAPIPath", "containerPorts")))
			}
		})
	}
}

func TestLoadMissingBricksList(t *testing.T) {
	dir := paths.New(t.TempDir()).Join("missing")
	loader, err := NewLoader(platform.GetPlatform(nil), dir, nil, nil)
	require.NoError(t, err)
	index := loader.Load()
	require.NotNil(t, index)
	assert.Empty(t, index.ListBricks())
	assert.False(t, dir.Join(bricksListFileName).Exist())
}

func TestLoadBrickYamlBrickIndex(t *testing.T) {

	t.Run("get files of a brick in the yaml index", func(t *testing.T) {
		loader, err := NewLoader(platform.GetPlatform(nil), paths.New("testdata/0.4.8"), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()

		brick, found := bricksIndex.FindBrickByID("arduino:a-good-brick")
		require.True(t, found)
		assert.Equal(t, paths.New("testdata/0.4.8"), brick.FullPath)

		content, err := brick.GetReadmeFile()
		require.NoError(t, err)
		require.Equal(t, "# i-am-a-readme-file", content)

		compose, found := brick.GetComposeFile()
		require.True(t, found)
		require.Equal(t, paths.New("testdata/0.4.8/compose/arduino/a-good-brick/brick_compose.yaml"), compose)

		api, found := brick.GetApiDocPath()
		require.True(t, found)
		require.Equal(t, paths.New("testdata/0.4.8/api-docs/arduino/app_bricks/a-good-brick/API.md"), api)

		ports := brick.GetPorts()
		require.Equal(t, []string{"6000", "8080"}, ports)
	})

	t.Run("find a brick in local bricks", func(t *testing.T) {
		loader, err := NewLoader(platform.GetPlatform(nil), paths.New("testdata/0.4.8"), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()
		brickWithLoca := bricksIndex.WithAppBricks([]Brick{{ID: "my-first-brick", Source: Local}})
		brick, found := brickWithLoca.FindBrickByID("my-first-brick")
		require.True(t, found)
		require.Equal(t, "my-first-brick", brick.ID)
		require.Equal(t, Local, brick.Source)
	})

	t.Run("local brick has priority to yaml index", func(t *testing.T) {
		loader, err := NewLoader(platform.GetPlatform(nil), paths.New("testdata/0.4.8"), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()
		brickWithLoca := bricksIndex.WithAppBricks([]Brick{{ID: "arduino:a-good-brick", Source: Local}})
		brick, found := brickWithLoca.FindBrickByID("arduino:a-good-brick")
		require.True(t, found)
		require.Equal(t, "arduino:a-good-brick", brick.ID)
		require.Equal(t, Local, brick.Source)
	})

	t.Run("app bricks do not leak into the shared index", func(t *testing.T) {
		loader, err := NewLoader(platform.GetPlatform(nil), paths.New("testdata/0.4.8"), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()
		_ = bricksIndex.WithAppBricks([]Brick{{ID: "my-first-brick"}})
		_, found := bricksIndex.FindBrickByID("my-first-brick")
		require.False(t, found)
		require.False(t, bricksIndex.IsLocal("my-first-brick"))
	})

	t.Run("get a brick for supported board", func(t *testing.T) {
		t.Run("no-board", func(t *testing.T) {
			loader, err := NewLoader(platform.Platform{BoardName: ""}, paths.New("testdata/0.4.8"), nil, nil)
			require.NoError(t, err)
			bricksIndex := loader.Load()
			bricks := bricksIndex.ListBricks()
			require.Len(t, bricks, 3)
		})

		t.Run("foo-board", func(t *testing.T) {
			platform := platform.Platform{BoardName: "foo-board"}
			loader, err := NewLoader(platform, paths.New("testdata/0.4.8"), nil, nil)
			require.NoError(t, err)
			bricksIndex := loader.Load()
			bricks := bricksIndex.ListBricks()
			require.Len(t, bricks, 3)
		})
		t.Run("another-board", func(t *testing.T) {
			platform := platform.Platform{BoardName: "another-board"}
			loader, err := NewLoader(platform, paths.New("testdata/0.4.8"), nil, nil)
			require.NoError(t, err)
			bricksIndex := loader.Load()
			bricks := bricksIndex.ListBricks()
			require.Len(t, bricks, 2)
		})
	})

	t.Run("get by platform compose files", func(t *testing.T) {
		// Force a Ventunoq platform to test the retrieval of platform-specific compose file
		ventunoq := platform.Platform{
			FQBN:       "arduino:zephyr:ventunoq",
			PlatformID: "arduino:zephyr",
			BoardName:  "ventunoq",
		}
		loader, err := NewLoader(ventunoq, paths.New("testdata/0.4.8"), nil, nil)
		require.NoError(t, err)
		bricksIndex := loader.Load()

		brick, found := bricksIndex.FindBrickByID("arduino:a-good-brick-by-platform")
		require.True(t, found)
		assert.Equal(t, paths.New("testdata/0.4.8"), brick.FullPath)

		compose, found := brick.GetComposeFile()
		require.True(t, found)
		require.Equal(t, paths.New("testdata/0.4.8/compose/arduino/a-good-brick-by-platform/brick_compose.ventunoq.yaml"), compose)

	})
}

func TestLoadRelease(t *testing.T) {
	dir := paths.New(t.TempDir())
	require.NoError(t, WriteBricksList(dir, []Brick{{ID: "arduino:web_ui", Name: "Web UI"}}))
	require.NoError(t, WriteFrozenBricksConfig(dir, []Brick{{
		ID: "acme:hello", Name: "Hello", Source: Index, Version: "1.2.0",
		Variables: []BrickVariable{{Name: "GREETING", DefaultValue: "hi"}, {Name: "TOKEN", Secret: true}},
	}}))

	data, err := dir.Join(bricksListFileName).ReadFile()
	require.NoError(t, err)
	assert.NotContains(t, string(data), "acme:hello", "the bricks list holds the built-in bricks only")
	assert.NotContains(t, string(data), "version:")

	index, err := loadRelease(dir, nil)
	require.NoError(t, err)
	assert.True(t, index.IsBuiltIn("arduino:web_ui"))
	assert.False(t, index.IsBuiltIn("acme:hello"))
	assert.True(t, index.IsFromIndex("acme:hello"))

	// The frozen config is found in its version only, with the variables as the brick declares them.
	brick, found := index.FindBrick("acme:hello", "1.2.0")
	require.True(t, found)
	assert.Equal(t, "Hello", brick.Name)
	assert.Equal(t, Index, brick.Source)
	assert.Equal(t, "acme", brick.Namespace)
	assert.Equal(t, "1.2.0", brick.Version)
	assert.Equal(t, []BrickVariable{{Name: "GREETING", DefaultValue: "hi"}, {Name: "TOKEN", Secret: true}}, brick.Variables)
	assert.Nil(t, brick.FullPath, "a frozen config comes without files")
	_, found = index.FindBrick("acme:hello", "1.0.0")
	assert.False(t, found)
	_, found = index.FindBrickByID("acme:hello")
	assert.False(t, found, "without a version, only an installed brick is found")
	assert.False(t, index.IsInstalled("acme:hello", "1.2.0"))

	// A release without bricks from the bricks index has no frozen config.
	other := paths.New(t.TempDir())
	require.NoError(t, WriteBricksList(other, []Brick{{ID: "arduino:web_ui", Name: "Web UI"}}))
	index, err = loadRelease(other, nil)
	require.NoError(t, err)
	assert.Empty(t, index.frozenBricks)
}

// loadRelease loads the bricks a release froze in dir, as a board does.
func loadRelease(dir, bricksDir *paths.Path) (*BricksIndex, error) {
	loader, err := NewReleaseLoader(platform.Platform{}, dir, bricksDir)
	if err != nil {
		return nil, err
	}
	return loader.Load(), nil
}

func TestWriteFrozenBricksConfigRejectsBricksNotFromTheIndex(t *testing.T) {
	err := WriteFrozenBricksConfig(paths.New(t.TempDir()), []Brick{{ID: "arduino:web_ui", Source: BuiltIn}})
	require.ErrorContains(t, err, `brick "arduino:web_ui" is not installed from the bricks index`)
}

func TestLoadReleaseInvalidFrozenConfig(t *testing.T) {
	for name, content := range map[string]string{
		"missing version": "bricks:\n  - id: acme:hello\n    name: Hello\n",
		"invalid id":      "bricks:\n  - id: Acme:Hello\n    version: 1.0.0\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := paths.New(t.TempDir())
			require.NoError(t, dir.Join(frozenBricksConfigFileName).WriteFile([]byte(content)))
			_, err := loadRelease(dir, nil)
			require.ErrorContains(t, err, "invalid "+frozenBricksConfigFileName)
		})
	}
}

func TestFrozenBrickWithInstalledFiles(t *testing.T) {
	dir := paths.New(t.TempDir())
	require.NoError(t, WriteFrozenBricksConfig(dir, []Brick{{
		ID: "acme:hello", Name: "Frozen", Source: Index, Version: "1.0.0",
		Variables: []BrickVariable{{Name: "GREETING", DefaultValue: "hi"}},
	}}))
	bricksDir := paths.New(t.TempDir())
	// The installed copy declares another config: the frozen one counts.
	writeInstalledBrick(t, bricksDir, "acme/hello/1.0.0", "id: acme:hello\nname: Installed\nvariables:\n  - name: OTHER\n")
	writeInstalledBrick(t, bricksDir, "acme/hello/2.0.0", "id: acme:hello\nname: Newer\n")
	index, err := loadRelease(dir, bricksDir)
	require.NoError(t, err)

	brick, found := index.FindBrick("acme:hello", "1.0.0")
	require.True(t, found)
	assert.Equal(t, "Frozen", brick.Name)
	assert.Equal(t, []BrickVariable{{Name: "GREETING", DefaultValue: "hi"}}, brick.Variables)
	assert.Equal(t, bricksDir.Join("acme", "hello", "1.0.0", releaseSrcDir, "acme", "hello"), brick.FullPath, "the files are of the installed version")
	assert.Equal(t, "1.0.0", brick.Version)
	assert.True(t, brick.Source.IsIndex())
	assert.True(t, index.IsInstalled("acme:hello", "1.0.0"))

	// Another installed version has its own config.
	other, found := index.FindBrick("acme:hello", "2.0.0")
	require.True(t, found)
	assert.Equal(t, "Newer", other.Name)

	// Without a version, the frozen config does not count: the brick is the latest installed one.
	byID, found := index.FindBrickByID("acme:hello")
	require.True(t, found)
	assert.Equal(t, "Newer", byID.Name)
	listed := index.ListBricks()
	require.Len(t, listed, 1)
	assert.Equal(t, "Newer", listed[0].Name)
}

func TestListBricksSupportedBoard(t *testing.T) {
	brick1 := Brick{ID: "foo:1", Name: "brick1", SupportedBoards: nil}
	brick2 := Brick{ID: "foo:2", Name: "brick2", SupportedBoards: []string{"foo"}}
	brick3 := Brick{ID: "foo:3", Name: "brick3", SupportedBoards: []string{"foo", "bar"}}

	tests := []struct {
		name       string
		platform   platform.Platform
		wantBricks []Brick
	}{
		{
			name:       "all bricks supported when no board specified",
			platform:   platform.Platform{BoardName: ""},
			wantBricks: []Brick{brick1, brick2, brick3},
		},
		{
			name:       "all foo bricks and bricks without supported board specified",
			platform:   platform.Platform{BoardName: "foo"},
			wantBricks: []Brick{brick1, brick2, brick3},
		},
		{
			name:       "only bar bricks and bricks without supported board specified",
			platform:   platform.Platform{BoardName: "bar"},
			wantBricks: []Brick{brick1, brick3},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			brickYaml := YamlBricksIndex{
				Bricks: []Brick{brick1, brick2, brick3},
			}
			tmpDir := paths.New(t.TempDir())
			f, err := tmpDir.Join("bricks-list.yaml").Create()
			require.NoError(t, err)
			err = yaml.NewEncoder(f).Encode(brickYaml)
			require.NoError(t, err)
			err = f.Close()
			require.NoError(t, err)

			loader, err := NewLoader(tt.platform, tmpDir, nil, nil)
			require.NoError(t, err)
			b := loader.Load()

			got := b.ListBricks()
			for i := range got {
				require.Equal(t, tt.wantBricks[i].ID, got[i].ID)
			}
		})
	}
}

func TestGetMatchingService(t *testing.T) {
	tests := []struct {
		name             string
		requiresServices []RequiresService
		brickInstance    BrickInstance
		wantServices     []string
		wantErr          bool
	}{
		{
			name:             "no requires_services returns empty slice",
			requiresServices: nil,
			brickInstance:    BrickInstance{Model: "some-model"},
			wantServices:     []string{},
		},
		{
			name: "service with no when condition matches unconditionally",
			requiresServices: []RequiresService{
				{ID: "service-a", When: nil},
			},
			brickInstance: BrickInstance{Model: "any-model"},
			wantServices:  []string{"service-a"},
		},
		{
			name: "service with when but no model field matches unconditionally",
			requiresServices: []RequiresService{
				{ID: "service-b", When: &RequiresServiceMatch{Model: nil}},
			},
			brickInstance: BrickInstance{Model: "any-model"},
			wantServices:  []string{"service-b"},
		},
		{
			name: "service with matching model pattern returns service ID",
			requiresServices: []RequiresService{
				{ID: "service-c", When: &RequiresServiceMatch{Model: new("mobilenet-*")}},
			},
			brickInstance: BrickInstance{Model: "mobilenet-image-classification"},
			wantServices:  []string{"service-c"},
		},
		{
			name: "service with non-matching model pattern returns empty slice",
			requiresServices: []RequiresService{
				{ID: "service-d", When: &RequiresServiceMatch{Model: new("mobilenet-*")}},
			},
			brickInstance: BrickInstance{Model: "yolo-object-detection"},
			wantServices:  []string{},
		},
		{
			name: "only second service matches",
			requiresServices: []RequiresService{
				{ID: "service-e", When: &RequiresServiceMatch{Model: new("mobilenet-*")}},
				{ID: "service-f", When: &RequiresServiceMatch{Model: new("yolo-*")}},
			},
			brickInstance: BrickInstance{Model: "yolo-object-detection"},
			wantServices:  []string{"service-f"},
		},
		{
			name: "multiple services match and all are returned",
			requiresServices: []RequiresService{
				{ID: "service-g", When: &RequiresServiceMatch{Model: new("mobilenet-*")}},
				{ID: "service-h", When: nil},
			},
			brickInstance: BrickInstance{Model: "mobilenet-image-classification"},
			wantServices:  []string{"service-g", "service-h"},
		},
		{
			name: "no service matches returns empty slice",
			requiresServices: []RequiresService{
				{ID: "service-i", When: &RequiresServiceMatch{Model: new("mobilenet-*")}},
				{ID: "service-j", When: &RequiresServiceMatch{Model: new("yolo-*")}},
			},
			brickInstance: BrickInstance{Model: "resnet-classification"},
			wantServices:  []string{},
		},
		{
			name: "model downloaded by link matches its runner pattern",
			requiresServices: []RequiresService{
				{ID: "arduino:llamacpp", When: &RequiresServiceMatch{Model: new("llamacpp:*")}},
				{ID: "arduino:genie", When: &RequiresServiceMatch{Model: new("genie:*")}},
			},
			brickInstance: BrickInstance{Model: "llamacpp:unsloth/Qwen3.5-0.8B-GGUF/Qwen3.5-0.8B-Q8_0"},
			wantServices:  []string{"arduino:llamacpp"},
		},
		{
			name: "invalid pattern returns error",
			requiresServices: []RequiresService{
				{ID: "service-k", When: &RequiresServiceMatch{Model: new("[invalid")}},
			},
			brickInstance: BrickInstance{Model: "any-model"},
			wantErr:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			brick := Brick{RequiresServices: tt.requiresServices}
			got, err := brick.GetMatchingService(tt.brickInstance)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.wantServices, got)
			}
		})
	}
}

func TestMatchString(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		s       string
		want    bool
		wantErr bool
	}{
		{
			name:    "exact match",
			pattern: "genie:mini",
			s:       "genie:mini",
			want:    true,
		},
		{
			name:    "exact non-match",
			pattern: "genie:",
			s:       "genie:mini",
		},
		{
			name:    "trailing wildcard",
			pattern: "genie:*",
			s:       "genie:mini",
			want:    true,
		},
		{
			name:    "trailing wildcard, nothing left",
			pattern: "genie:*",
			s:       "genie:",
			want:    true,
		},
		{
			name:    "trailing wildcard, wrong prefix",
			pattern: "genie:*",
			s:       "llamacpp:mini",
		},
		{
			name:    "wildcard crosses the slash",
			pattern: "llamacpp:*",
			s:       "llamacpp:unsloth/Qwen3.5-0.8B-GGUF/Qwen3.5-0.8B-Q8_0",
			want:    true,
		},
		{
			name:    "leading wildcard",
			pattern: "*-Q8_0",
			s:       "llamacpp:unsloth/repo/model-Q8_0",
			want:    true,
		},
		{
			name:    "leading wildcard, wrong suffix",
			pattern: "*-Q8_0",
			s:       "llamacpp:unsloth/repo/model-Q4_0",
		},
		{
			name:    "wildcard in the middle",
			pattern: "llamacpp:*Q8_0",
			s:       "llamacpp:unsloth/repo/model-Q8_0",
			want:    true,
		},
		{
			name:    "prefix fails",
			pattern: "genie:*-Q8_0",
			s:       "llamacpp:model-Q8_0",
		},
		{
			name:    "suffix fails",
			pattern: "genie:*-Q8_0",
			s:       "genie:model-Q4_0",
		},
		{
			name:    "both ends fail",
			pattern: "genie:*-Q8_0",
			s:       "llamacpp:model-Q4_0",
		},
		{
			name:    "several wildcards",
			pattern: "*:*/repo/*-Q8_0",
			s:       "llamacpp:unsloth/repo/model-Q8_0",
			want:    true,
		},
		{
			name:    "several wildcards, wrong order",
			pattern: "*repo*unsloth*",
			s:       "llamacpp:unsloth/repo/model",
		},
		{
			name:    "lone wildcard",
			pattern: "*",
			s:       "llamacpp:unsloth/repo/model",
			want:    true,
		},
		{
			name:    "lone wildcard, empty string",
			pattern: "*",
			s:       "",
			want:    true,
		},
		{
			name:    "ends overlap",
			pattern: "a*a",
			s:       "a",
		},
		{
			name:    "ends touch",
			pattern: "a*a",
			s:       "aa",
			want:    true,
		},
		{
			name:    "empty pattern",
			pattern: "",
			s:       "genie:mini",
		},
		{
			name:    "question mark",
			pattern: "genie:min?",
			s:       "genie:mini",
			wantErr: true,
		},
		{
			name:    "character class",
			pattern: "genie:[mp]*",
			s:       "genie:mini",
			wantErr: true,
		},
		{
			name:    "closing bracket",
			pattern: "genie:mini]",
			s:       "genie:mini]",
			wantErr: true,
		},
		{
			name:    "escape",
			pattern: `genie:\*`,
			s:       "genie:*",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := matchString(tt.pattern, tt.s)
			if tt.wantErr {
				require.Error(t, err)
				assert.False(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRequiresServicesUnmarshalYAML(t *testing.T) {
	tests := []struct {
		name        string
		yaml        string
		want        RequiresServices
		wantErr     bool
		errContains string
	}{
		{
			name: "list of plain strings",
			yaml: `
- arduino:genie_audio
- arduino:other_service
`,
			want: RequiresServices{
				{ID: "arduino:genie_audio"},
				{ID: "arduino:other_service"},
			},
		},
		{
			name: "list of structs with when condition",
			yaml: `
- id: arduino:genie
  when:
    model: genie:*
- id: arduino:llamacpp_npu
  when:
    model: llamacpp:*
`,
			want: RequiresServices{
				{ID: "arduino:genie", When: &RequiresServiceMatch{Model: new("genie:*")}},
				{ID: "arduino:llamacpp_npu", When: &RequiresServiceMatch{Model: new("llamacpp:*")}},
			},
		},
		{
			name: "mixed plain strings and structs",
			yaml: `
- arduino:genie_audio
- id: arduino:genie
  when:
    model: genie:*
`,
			want: RequiresServices{
				{ID: "arduino:genie_audio"},
				{ID: "arduino:genie", When: &RequiresServiceMatch{Model: new("genie:*")}},
			},
		},
		{
			name: "struct with no when condition",
			yaml: `
- id: arduino:genie
`,
			want: RequiresServices{
				{ID: "arduino:genie"},
			},
		},
		{
			name:        "not a sequence",
			yaml:        `arduino:genie_audio`,
			wantErr:     true,
			errContains: "requires_services: expected a sequence",
		},
		{
			name: "unexpected node type in sequence",
			yaml: `
- - nested
`,
			wantErr:     true,
			errContains: "requires_services: unexpected node type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got RequiresServices
			err := yaml.Unmarshal([]byte(tt.yaml), &got)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestLoadResolvesModelNameByBoard(t *testing.T) {
	yamlContent := `bricks:
- id: arduino:brick-a
  name: Brick A
  model_name: default-model
  model_by_boards:
  - platform: ventunoq
    model: ventunoq-model
  - platform: portenta
    model: portenta-model
- id: arduino:brick-b
  name: Brick B
  model_name: only-default
`

	tests := []struct {
		name            string
		boardName       string
		wantBrickAModel string
		wantBrickBModel string
	}{
		{
			name:            "matching platform overrides default",
			boardName:       "ventunoq",
			wantBrickAModel: "ventunoq-model",
			wantBrickBModel: "only-default",
		},
		{
			name:            "board not in list keeps default",
			boardName:       "opta",
			wantBrickAModel: "default-model",
			wantBrickBModel: "only-default",
		},
		{
			name:            "empty board keeps default",
			boardName:       "",
			wantBrickAModel: "default-model",
			wantBrickBModel: "only-default",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tempDir := t.TempDir()
			brickIndex := paths.New(tempDir, "bricks-list.yaml")
			require.NoError(t, os.WriteFile(brickIndex.String(), []byte(yamlContent), 0600))

			loader, err := NewLoader(platform.Platform{BoardName: tt.boardName}, paths.New(tempDir), nil, nil)
			require.NoError(t, err)
			index := loader.Load()

			brickA, found := index.FindBrickByID("arduino:brick-a")
			require.True(t, found)
			assert.Equal(t, tt.wantBrickAModel, brickA.ModelName)

			brickB, found := index.FindBrickByID("arduino:brick-b")
			require.True(t, found)
			assert.Equal(t, tt.wantBrickBModel, brickB.ModelName)
		})
	}
}

func TestFindAppBrick(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	writeInstalledBrick(t, bricksDir, "acme/camera/1.0.0", "id: acme:camera\nname: Camera\n")
	writeInstalledBrick(t, bricksDir, "acme/mic/1.0.0", "id: acme:mic\nname: Mic\n")
	index := &BricksIndex{
		platform:      platform.Platform{BoardName: "unoq"},
		AppBricks:     []Brick{{ID: "acme:local", Name: "Local"}},
		BuiltInBricks: []Brick{{ID: "arduino:builtin", Name: "Built-in"}},
		// The configs a release froze, as NewReleaseLoader reads them.
		frozenBricks: []Brick{
			{ID: "acme:hello", Name: "Hello", Source: Index, Version: "1.0.0"},
			{ID: "acme:mic", Name: "Mic", Source: Index, Version: "1.0.0"},
		},
		installed: loadInstalledBricks(platform.Platform{BoardName: "unoq"}, bricksDir),
	}

	tests := []struct {
		name, id, version string
		wantName          string // empty if no definition is returned
		wantStatus        AppBrickStatus
	}{
		{"a local brick", "acme:local", "", "Local", AppBrickInstalled},
		{"a built-in brick", "arduino:builtin", "", "Built-in", AppBrickInstalled},
		{"an installed brick", "acme:camera", "", "Camera", AppBrickInstalled},
		{"an installed brick in the pinned version", "acme:camera", "1.0.0", "Camera", AppBrickInstalled},
		{"a pinned version that is not installed", "acme:camera", "2.0.0", "", AppBrickNotFound},
		{"a brick that is not installed", "acme:audio", "", "", AppBrickNotFound},
		{"a brick a release froze, not installed yet", "acme:hello", "1.0.0", "Hello", AppBrickNotInstalled},
		{"a brick a release froze, installed", "acme:mic", "1.0.0", "Mic", AppBrickInstalled},
		{"a pinned built-in brick", "arduino:builtin", "1.0.0", "", AppBrickNotFound},
		{"a pinned local brick", "acme:local", "1.0.0", "", AppBrickNotFound},
		{"an invalid id", "Acme:Audio", "", "", AppBrickNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			brick, status := index.FindAppBrick(test.id, test.version)
			require.Equal(t, test.wantStatus, status)
			if test.wantName == "" {
				require.Nil(t, brick)
				return
			}
			require.NotNil(t, brick)
			require.Equal(t, test.wantName, brick.Name)
		})
	}
}

func TestCheckAppBrick(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	write := func(folder, config string) { writeInstalledBrick(t, bricksDir, folder, config) }
	write("acme/camera/1.0.0", "id: acme:camera\nname: Camera 1.0\n")
	write("acme/camera/1.2.0", "id: acme:camera\nname: Camera 1.2\n")
	write("acme/camera/2.0.0", "id: acme:camera\nname: Camera 2.0\nsupported_boards: [other]\n")
	write("acme/local/1.0.0", "id: acme:local\nname: Installed local\n")
	write("arduino/builtin/1.0.0", "id: arduino:builtin\nname: Installed built-in\n")
	index := &BricksIndex{
		platform:      platform.Platform{BoardName: "unoq"},
		AppBricks:     []Brick{{ID: "acme:local", Name: "Local"}},
		BuiltInBricks: []Brick{{ID: "arduino:builtin", Name: "Built-in"}},
		installed:     loadInstalledBricks(platform.Platform{BoardName: "unoq"}, bricksDir),
	}

	tests := []struct {
		name, id, version string
		// want is name@version of the definition returned, empty if none is.
		want string
		// wantErr is a part of the error, empty if no error is expected.
		wantErr string
	}{
		{name: "an unpinned local brick", id: "acme:local", want: "Local@"},
		{name: "a pinned local brick", id: "acme:local", version: "1.0.0", wantErr: "acme:local is not installed from the bricks index"},
		{name: "an unpinned built-in brick", id: "arduino:builtin", want: "Built-in@"},
		{name: "a pinned built-in brick", id: "arduino:builtin", version: "1.0.0", wantErr: "arduino:builtin is not installed from the bricks index"},
		{name: "an unpinned installed brick is the latest that supports the board", id: "acme:camera", want: "Camera 1.2@1.2.0"},
		{name: "a pinned installed brick is that version", id: "acme:camera", version: "1.0.0", want: "Camera 1.0@1.0.0"},
		{name: "a pinned version that is not installed is accepted", id: "acme:camera", version: "1.1.0"},
		{name: "a pinned version that does not support the board is accepted", id: "acme:camera", version: "2.0.0"},
		{name: "an unpinned brick that is not installed is accepted", id: "acme:audio"},
		{name: "a pinned brick that is not installed is accepted", id: "acme:audio", version: "1.0.0"},
		{name: "an invalid id", id: "Acme:Audio", wantErr: `invalid brick id "Acme:Audio"`},
		{name: "an id without namespace", id: "audio", wantErr: `invalid brick id "audio"`},
		{name: "an invalid version", id: "acme:audio", version: "1.0.0+", wantErr: `invalid version "1.0.0+" for acme:audio`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			brick, err := index.CheckAppBrick(test.id, test.version)
			if test.wantErr != "" {
				require.ErrorIs(t, err, ErrInvalidAppBrick)
				require.ErrorContains(t, err, test.wantErr)
				require.Nil(t, brick)
				return
			}
			require.NoError(t, err)
			if test.want == "" {
				require.Nil(t, brick)
				return
			}
			require.NotNil(t, brick)
			require.Equal(t, test.want, brick.Name+"@"+brick.Version)
		})
	}
}

func TestSearchRemote(t *testing.T) {
	release := func(version string, boards ...string) RemoteRelease {
		return RemoteRelease{Version: semver.MustParse(version), SupportedBoards: boards}
	}
	index := &BricksIndex{remote: []RemoteBrick{
		{
			ID: "sensorlab:air_quality", Name: "Air Quality Monitor", Namespace: "sensorlab", Author: "SensorLab",
			Description: "Read air quality metrics from I2C sensors.",
			Releases:    []RemoteRelease{release("0.3.1")},
		},
		{
			ID: "acme:camera", Name: "Camera Brick", Namespace: "acme", Author: "ACME Corporation",
			Description: "Capture frames from USB cameras.",
			Releases:    []RemoteRelease{release("1.0.0"), release("1.1.0"), release("2.0.0", "ventunoq")},
		},
		{
			ID: "acme:audio", Name: "Audio", Namespace: "acme", Author: "ACME Corporation",
			Releases: []RemoteRelease{release("1.0.0", "ventunoq")},
		},
	}}

	ids := func(bricks []*RemoteBrick) []string {
		res := make([]string, 0, len(bricks))
		for _, b := range bricks {
			res = append(res, b.ID)
		}
		return res
	}

	unoq := platform.Platform{BoardName: "unoq"}
	tests := []struct {
		query    string
		platform platform.Platform
		want     []string
	}{
		{"", unoq, []string{"acme:camera", "sensorlab:air_quality"}},
		{"", platform.Platform{BoardName: "ventunoq"}, []string{"acme:audio", "acme:camera", "sensorlab:air_quality"}},
		{"", platform.Platform{}, []string{"acme:audio", "acme:camera", "sensorlab:air_quality"}},
		{"CAMERA", unoq, []string{"acme:camera"}},
		{"usb frames", unoq, []string{"acme:camera"}},
		{"usb sensors", unoq, []string{}},
		{"corporation", unoq, []string{"acme:camera"}},
		{"i2c", unoq, []string{"sensorlab:air_quality"}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%q board=%q", tt.query, tt.platform.BoardName), func(t *testing.T) {
			require.Equal(t, tt.want, ids(index.SearchRemote(tt.query, tt.platform)))
		})
	}
}

func TestFindBrick(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	write := func(folder, config string) { writeInstalledBrick(t, bricksDir, folder, config) }
	write("acme/camera/1.0.0", "id: acme:camera\nname: Camera 1.0\n")
	write("acme/camera/1.2.0", "id: acme:camera\nname: Camera 1.2\n")
	write("acme/camera/2.0.0", "id: acme:camera\nname: Camera 2.0\nsupported_boards: [other]\n")
	write("acme/broken/1.0.0", "id: acme:other\n")
	write("acme/local/1.0.0", "id: acme:local\nname: Installed local\n")
	write("arduino/builtin/1.0.0", "id: arduino:builtin\nname: Installed built-in\n")
	index := &BricksIndex{
		platform:      platform.Platform{BoardName: "unoq"},
		AppBricks:     []Brick{{ID: "acme:local", Name: "Local"}},
		BuiltInBricks: []Brick{{ID: "arduino:builtin", Name: "Built-in"}},
		installed:     loadInstalledBricks(platform.Platform{BoardName: "unoq"}, bricksDir),
	}

	tests := []struct {
		name, id, version string
		want              string // name@version of the brick found, empty if not found
	}{
		{"unpinned is the latest installed that supports the board", "acme:camera", "", "Camera 1.2@1.2.0"},
		{"pinned is that version", "acme:camera", "1.0.0", "Camera 1.0@1.0.0"},
		{"the version is compared as semver", "acme:camera", "1.2", "Camera 1.2@1.2.0"},
		{"a pinned version that is not installed does not fall back", "acme:camera", "1.1.0", ""},
		{"a pinned version that does not support the board", "acme:camera", "2.0.0", ""},
		{"an invalid installed brick", "acme:broken", "1.0.0", ""},
		{"a brick that is not installed", "acme:audio", "1.0.0", ""},
		// local > built-in > installed: a pinned version never reaches an installed copy.
		{"an unpinned local brick", "acme:local", "", "Local@"},
		{"a pinned local brick", "acme:local", "1.0.0", ""},
		{"an unpinned built-in brick", "arduino:builtin", "", "Built-in@"},
		{"a pinned built-in brick", "arduino:builtin", "1.0.0", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			brick, found := index.FindBrick(test.id, test.version)
			if test.want == "" {
				require.False(t, found)
				return
			}
			require.True(t, found)
			require.Equal(t, test.want, brick.Name+"@"+brick.Version)
		})
	}
}

func TestFindRemoteRelease(t *testing.T) {
	release := func(version string, boards ...string) RemoteRelease {
		return RemoteRelease{Version: semver.MustParse(version), SupportedBoards: boards}
	}
	index := &BricksIndex{remote: []RemoteBrick{
		{ID: "acme:camera", Releases: []RemoteRelease{release("1.10.0", "ventunoq"), release("1.2.0"), release("1.9.0", "unoq", "ventunoq")}},
		{ID: "acme:audio", Releases: []RemoteRelease{release("1.0.0", "ventunoq")}},
		{ID: "acme:empty"},
	}}
	unoq := platform.Platform{BoardName: "unoq"}

	tests := []struct {
		name     string
		id       string
		version  string
		platform platform.Platform
		want     string
		wantErr  error
	}{
		{"latest release, compared as semver", "acme:camera", "", platform.Platform{BoardName: "ventunoq"}, "1.10.0", nil},
		// An older release that supports the board is not chosen instead.
		{"latest release not supported", "acme:camera", "", unoq, "", ErrUnsupportedBoard},
		{"any board without a board name", "acme:camera", "", platform.Platform{}, "1.10.0", nil},
		{"given version", "acme:camera", "1.2.0", unoq, "1.2.0", nil},
		{"given version, compared as semver", "acme:camera", "1.2", unoq, "1.2.0", nil},
		{"given version not supported", "acme:camera", "1.10.0", unoq, "", ErrUnsupportedBoard},
		{"no release supported", "acme:audio", "", unoq, "", ErrUnsupportedBoard},
		{"missing version", "acme:camera", "9.9.9", unoq, "", ErrReleaseNotFound},
		{"no releases", "acme:empty", "", unoq, "", ErrReleaseNotFound},
		{"missing brick", "acme:missing", "", unoq, "", ErrBrickNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var version *semver.Version
			if tt.version != "" {
				version = semver.MustParse(tt.version)
			}
			brick, release, err := index.FindRemoteRelease(tt.id, version, tt.platform)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				require.Nil(t, brick)
				require.Nil(t, release)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.id, brick.ID)
			require.Equal(t, tt.want, release.Version.String())
		})
	}

	// The resolution of the bricks of an app falls back to the latest release that supports the board.
	camera, err := index.FindRemoteBrick("acme:camera")
	require.NoError(t, err)
	latestSupported, err := camera.FindRelease(nil, unoq)
	require.NoError(t, err)
	require.Equal(t, "1.9.0", latestSupported.Version.String())

	releases := camera.SupportedReleases(unoq)
	versions := make([]string, 0, len(releases))
	for _, r := range releases {
		versions = append(versions, r.Version.String())
	}
	require.Equal(t, []string{"1.2.0", "1.9.0"}, versions)
}

func TestBricksIndexWithRemote(t *testing.T) {
	index := &BricksIndex{BuiltInBricks: []Brick{{ID: "arduino:web_ui"}}}
	require.False(t, index.HasRemoteIndex())

	withRemote := index.WithRemote([]RemoteBrick{{ID: "acme:camera", Name: "Camera", Namespace: "acme"}})
	require.True(t, withRemote.HasRemoteIndex())
	brick, err := withRemote.FindRemoteBrick("acme:camera")
	require.NoError(t, err)
	require.Equal(t, "Camera", brick.Name)
	require.True(t, withRemote.IsBuiltIn("arduino:web_ui"), "the rest of the index is kept")
	require.False(t, index.HasRemoteIndex(), "the index is not modified")
}

func TestMergeVersions(t *testing.T) {
	v := semver.MustParse
	releases := []*RemoteRelease{{Version: v("1.0.0"), Size: 100}, {Version: v("1.2.0"), Size: 120}} // from the oldest, as SupportedReleases

	t.Run("not installed lists the releases from the newest", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Size: 120},
			{Version: "1.0.0", Size: 100},
		}, mergeVersions(nil, releases))
	})

	t.Run("installed versions are marked, also the ones not released", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Size: 120},
			{Version: "1.0.0", Installed: true, Size: 100},
			{Version: "0.9.0", Installed: true, Orphan: true},
		}, mergeVersions([]string{"1.0.0", "0.9.0"}, releases))
	})

	t.Run("equal versions are merged, keeping the one of the index", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Installed: true, Size: 120},
			{Version: "1.0.0", Size: 100},
		}, mergeVersions([]string{"1.2"}, releases))
	})

	t.Run("an installed version newer than the releases comes first", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "2.0.0", Installed: true, Orphan: true},
			{Version: "1.2.0", Size: 120},
			{Version: "1.0.0", Installed: true, Size: 100},
		}, mergeVersions([]string{"2.0.0", "1.0.0"}, releases))
	})

	t.Run("a brick not in the index has only its installed versions, all orphan", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "1.0.0", Installed: true, Orphan: true},
		}, mergeVersions([]string{"1.0.0"}, nil))
	})

	t.Run("invalid versions are skipped", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "1.0.0", Installed: true, Orphan: true},
		}, mergeVersions([]string{"1.0.0", "not-a-version"}, nil))
	})
}

// catalogIndex is an index with a brick of every source: built-in, local, installed (one of them
// no longer in the remote bricks index) and only in the remote bricks index.
func catalogIndex(t *testing.T) *BricksIndex {
	bricksDir := paths.New(t.TempDir())
	writeInstalledBrick(t, bricksDir, "acme/weather/1.0.0", "id: acme:weather\nname: Weather\n")
	writeInstalledBrick(t, bricksDir, "acme/old/1.0.0", "id: acme:old\nname: Old\n")
	release := func(version string, boards ...string) RemoteRelease {
		return RemoteRelease{Version: semver.MustParse(version), Size: 10, SupportedBoards: boards}
	}
	unoq := platform.Platform{BoardName: "unoq"}
	return &BricksIndex{
		BuiltInBricks: []Brick{{ID: "arduino:camera", Name: "Camera", Source: BuiltIn}},
		AppBricks:     []Brick{{ID: "my_local", Name: "Local", Source: Local}},
		installed:     loadInstalledBricks(unoq, bricksDir),
		remote: []RemoteBrick{
			{ID: "acme:weather", Name: "Weather", Description: "forecast", Releases: []RemoteRelease{release("1.0.0"), release("1.2.0")}},
			{ID: "acme:radio", Name: "Radio", Releases: []RemoteRelease{release("0.1.0")}},
			{ID: "acme:audio", Name: "Audio", Releases: []RemoteRelease{release("1.0.0", "ventunoq")}},
		},
		platform: unoq,
	}
}

// describe returns the id, the source, the orphan flag and the versions of a brick of the catalog,
// with a * for the installed ones.
func describe(info BrickInfo) string {
	versions := make([]string, len(info.Versions))
	for i, v := range info.Versions {
		versions[i] = v.Version
		if v.Installed {
			versions[i] += "*"
		}
	}
	return fmt.Sprintf("%s %s orphan=%v [%s]", info.ID(), info.Source(), info.Orphan, strings.Join(versions, " "))
}

func TestCatalog(t *testing.T) {
	index := catalogIndex(t)
	unoq := platform.Platform{BoardName: "unoq"}

	require.Equal(t, []string{
		"arduino:camera builtin orphan=false []",
		"my_local local orphan=false []",
		"acme:old index orphan=true [1.0.0*]",
		"acme:radio index orphan=false [0.1.0]",
		"acme:weather index orphan=false [1.2.0 1.0.0*]",
	}, f.Map(index.Catalog("", unoq), describe), "sorted by name; acme:audio has no release for the board")

	// An installed brick matches on its entry in the remote bricks index too.
	require.Equal(t, []string{"acme:weather index orphan=false [1.2.0 1.0.0*]"}, f.Map(index.Catalog("forecast", unoq), describe))
	require.Equal(t, []string{"acme:radio index orphan=false [0.1.0]"}, f.Map(index.Catalog("radio", unoq), describe))
	require.Empty(t, index.Catalog("nothing", unoq))

	weather := index.Catalog("weather", unoq)[0]
	require.Equal(t, "Weather", weather.Brick.Name)
	require.Equal(t, "forecast", weather.Remote.Description)
}

func TestCatalogBrick(t *testing.T) {
	index := catalogIndex(t)
	unoq := platform.Platform{BoardName: "unoq"}

	weather, found := index.CatalogBrick("acme:weather", unoq)
	require.True(t, found)
	require.Equal(t, "acme:weather index orphan=false [1.2.0 1.0.0*]", describe(weather))
	require.NotNil(t, weather.Brick)
	require.NotNil(t, weather.Remote)

	radio, found := index.CatalogBrick("acme:radio", unoq)
	require.True(t, found)
	require.Nil(t, radio.Brick, "not installed")
	require.Equal(t, "acme:radio index orphan=false [0.1.0]", describe(radio))

	_, found = index.CatalogBrick("acme:audio", unoq)
	require.False(t, found, "no release for the board")
	_, found = index.CatalogBrick("acme:missing", unoq)
	require.False(t, found)
}

func TestResolveAppBrick(t *testing.T) {
	index := catalogIndex(t)
	tests := []struct {
		id, version string
		want        string // name, source and status
	}{
		{"arduino:camera", "", "Camera builtin installed"},
		{"my_local", "", "Local local installed"},
		{"acme:weather", "1.0.0", "Weather index installed"},
		{"acme:weather", "1.2.0", "remote:Weather index not_installed"}, // a version that is not installed
		{"acme:radio", "", "remote:Radio index not_installed"},
		{"acme:missing", "", "  not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.id+"@"+tt.version, func(t *testing.T) {
			brick, remote, status := index.ResolveAppBrick(tt.id, tt.version)
			var name string
			var source Source
			switch {
			case brick != nil:
				name, source = brick.Name, brick.Source
				require.Nil(t, remote)
			case remote != nil:
				name, source = "remote:"+remote.Name, Index
			}
			require.Equal(t, tt.want, fmt.Sprintf("%s %s %s", name, source, status))
		})
	}
}
