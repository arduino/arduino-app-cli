// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"
	"go.bug.st/f"

	"github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

var unoQPlatform = platform.Platform{BoardName: "unoq"}

func TestBrickCreate(t *testing.T) {
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
	require.Nil(t, err)
	brickService := NewService(NoModelLookup, loader)

	t.Run("fails if brick id is not valid", func(t *testing.T) {
		err = brickService.BrickCreate(t.Context(), BrickCreateUpdateRequest{ID: "not-existing-id"}, mustEdit(t, paths.New("testdata/dummy-app")))
		require.ErrorIs(t, err, bricksindex.ErrInvalidAppBrick)
		require.ErrorContains(t, err, `invalid brick id "not-existing-id"`)
	})

	t.Run("fails if the requestes variable is not present in the brick definition", func(t *testing.T) {
		req := BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Variables: map[string]string{
			"NON_EXISTING_VARIABLE": "some-value",
		}}
		err = brickService.BrickCreate(t.Context(), req, mustEdit(t, paths.New("testdata/dummy-app")))
		require.Error(t, err)
		require.Equal(t, "variable \"NON_EXISTING_VARIABLE\" does not exist on brick \"arduino:arduino_cloud\"", err.Error())
	})

	t.Run("fails if a required variable is set empty", func(t *testing.T) {
		req := BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Variables: map[string]string{
			"ARDUINO_DEVICE_ID": "",
			"ARDUINO_SECRET":    "a-secret-a",
		}}
		err = brickService.BrickCreate(t.Context(), req, mustEdit(t, paths.New("testdata/dummy-app")))
		require.Error(t, err)
		require.Equal(t, "required variable \"ARDUINO_DEVICE_ID\" cannot be empty", err.Error())
	})

	t.Run("do not fail if a mandatory variable is not present", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-temp")
		err := tempDummyApp.RemoveAll()
		require.Nil(t, err)
		require.Nil(t, paths.New("testdata/dummy-app").CopyDirTo(tempDummyApp))

		req := BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Variables: map[string]string{
			"ARDUINO_SECRET": "a-secret-a",
		}}
		err = brickService.BrickCreate(t.Context(), req, mustEdit(t, tempDummyApp))
		require.NoError(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, "arduino:arduino_cloud", after.Descriptor.Bricks[0].ID)
		require.Equal(t, "", after.Descriptor.Bricks[0].Variables["ARDUINO_DEVICE_ID"])
		require.Equal(t, "a-secret-a", after.Descriptor.Bricks[0].Variables["ARDUINO_SECRET"])
	})

	t.Run("the brick is added if it does not exist in the app", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-temp")
		err := tempDummyApp.RemoveAll()
		require.Nil(t, err)
		require.Nil(t, paths.New("testdata/dummy-app").CopyDirTo(tempDummyApp))

		req := BrickCreateUpdateRequest{ID: "arduino:dbstorage_sqlstore"}
		err = brickService.BrickCreate(t.Context(), req, mustEdit(t, tempDummyApp))
		require.Nil(t, err)
		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 2)
		require.Equal(t, "arduino:dbstorage_sqlstore", after.Descriptor.Bricks[1].ID)
	})

	t.Run("the variables of a brick are updated", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-brick-override-temp")
		err := tempDummyApp.RemoveAll()
		require.Nil(t, err)
		err = paths.New("testdata/dummy-app").CopyDirTo(tempDummyApp)
		require.Nil(t, err)
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
		require.Nil(t, err)
		brickService := NewService(NoModelLookup, loader)

		deviceID := "this-is-a-device-id"
		secret := "this-is-a-secret"
		req := BrickCreateUpdateRequest{
			ID: "arduino:arduino_cloud",
			Variables: map[string]string{
				"ARDUINO_DEVICE_ID": deviceID,
				"ARDUINO_SECRET":    secret,
			},
		}

		err = brickService.BrickCreate(t.Context(), req, mustEdit(t, tempDummyApp))
		require.Nil(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, "arduino:arduino_cloud", after.Descriptor.Bricks[0].ID)
		require.Equal(t, deviceID, after.Descriptor.Bricks[0].Variables["ARDUINO_DEVICE_ID"])
		require.Equal(t, secret, after.Descriptor.Bricks[0].Variables["ARDUINO_SECRET"])
	})
}

func TestBrickCreateThirdParty(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	writeInstalled := func(version, variable string) {
		dir := bricksDir.Join("acme", "weather", version, "src", "acme", "weather")
		require.NoError(t, dir.MkdirAll())
		config := "id: acme:weather\nname: Weather\nvariables:\n  - name: " + variable + "\n    default_value: x\n"
		require.NoError(t, dir.Join("brick_config.yaml").WriteFile([]byte(config)))
	}
	writeInstalled("1.0.0", "CITY")
	writeInstalled("2.0.0", "LOCATION")

	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), bricksDir, nil)
	require.NoError(t, err)
	brickService := NewService(NoModelLookup, loader)

	newApp := func(t *testing.T) *paths.Path {
		appDir := paths.New(t.TempDir(), "app")
		require.NoError(t, paths.New("testdata/dummy-app").CopyDirTo(appDir))
		return appDir
	}
	// brickOf returns the brick with the given id in the app at appDir.
	brickOf := func(t *testing.T, appDir *paths.Path, id string) app.Brick {
		a, err := app.Load(appDir)
		require.NoError(t, err)
		i := slices.IndexFunc(a.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == id })
		require.NotEqual(t, -1, i, "brick %s not in the app", id)
		return a.Descriptor.Bricks[i]
	}
	create := func(t *testing.T, appDir *paths.Path, req BrickCreateUpdateRequest) error {
		return brickService.BrickCreate(t.Context(), req, mustEdit(t, appDir))
	}

	t.Run("a brick that is not installed is added", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:audio"}))
		require.Equal(t, app.Brick{ID: "acme:audio"}, brickOf(t, appDir, "acme:audio"))
	})

	t.Run("a brick that is not installed is added pinned to a version", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:audio", Version: new("1.2.0")}))
		require.Equal(t, app.Brick{ID: "acme:audio", Version: "1.2.0"}, brickOf(t, appDir, "acme:audio"))
	})

	t.Run("a version that is not installed is added", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("3.0.0")}))
		require.Equal(t, "3.0.0", brickOf(t, appDir, "acme:weather").Version)
	})

	t.Run("a brick that is not installed cannot be configured", func(t *testing.T) {
		appDir := newApp(t)
		err := create(t, appDir, BrickCreateUpdateRequest{ID: "acme:audio", Variables: map[string]string{"VOLUME": "10"}})
		require.ErrorIs(t, err, ErrBrickNotInstalled)
		err = create(t, appDir, BrickCreateUpdateRequest{ID: "acme:audio", Model: new("a-model")})
		require.ErrorIs(t, err, ErrBrickNotInstalled)

		a, err := app.Load(appDir)
		require.NoError(t, err)
		require.Len(t, a.Descriptor.Bricks, 1)
	})

	t.Run("the variables are checked against the pinned version", func(t *testing.T) {
		appDir := newApp(t)
		err := create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0"), Variables: map[string]string{"LOCATION": "Turin"}})
		require.ErrorContains(t, err, `variable "LOCATION" does not exist on brick "acme:weather"`)

		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0"), Variables: map[string]string{"CITY": "Turin"}}))
		require.Equal(t, app.Brick{ID: "acme:weather", Version: "1.0.0", Variables: map[string]string{"CITY": "Turin"}}, brickOf(t, appDir, "acme:weather"))
	})

	t.Run("an unpinned brick is checked against the latest installed version", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Variables: map[string]string{"LOCATION": "Turin"}}))
		require.Equal(t, app.Brick{ID: "acme:weather", Variables: map[string]string{"LOCATION": "Turin"}}, brickOf(t, appDir, "acme:weather"))
	})

	t.Run("without a version the pinned one is kept", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0")}))
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Variables: map[string]string{"CITY": "Turin"}}))
		require.Equal(t, app.Brick{ID: "acme:weather", Version: "1.0.0", Variables: map[string]string{"CITY": "Turin"}}, brickOf(t, appDir, "acme:weather"))
	})

	t.Run("a version that is not installed replaces the variables", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0"), Variables: map[string]string{"CITY": "Turin"}}))
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("3.0.0")}))
		require.Equal(t, app.Brick{ID: "acme:weather", Version: "3.0.0"}, brickOf(t, appDir, "acme:weather"))
	})

	t.Run("an empty version unpins the brick", func(t *testing.T) {
		appDir := newApp(t)
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0")}))
		require.NoError(t, create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("")}))
		require.Equal(t, app.Brick{ID: "acme:weather"}, brickOf(t, appDir, "acme:weather"))
	})

	t.Run("a built-in brick cannot be pinned", func(t *testing.T) {
		appDir := newApp(t)
		err := create(t, appDir, BrickCreateUpdateRequest{ID: "arduino:dbstorage_sqlstore", Version: new("1.0.0")})
		require.ErrorIs(t, err, bricksindex.ErrInvalidAppBrick)
	})

	t.Run("an invalid version", func(t *testing.T) {
		appDir := newApp(t)
		err := create(t, appDir, BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0+")})
		require.ErrorIs(t, err, bricksindex.ErrInvalidAppBrick)
	})
}

func TestUpdateBrick(t *testing.T) {
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
	require.Nil(t, err)
	brickService := NewService(NoModelLookup, loader)

	t.Run("fails if brick id does not exist into brick index", func(t *testing.T) {
		err = brickService.BrickUpdate(t.Context(), BrickCreateUpdateRequest{ID: "not-existing-id"}, f.Must(app.Load(paths.New("testdata/dummy-app"))))
		require.Error(t, err)
		require.Equal(t, "brick \"not-existing-id\" not found into the brick index", err.Error())
	})

	t.Run("fails if the version is set", func(t *testing.T) {
		err = brickService.BrickUpdate(t.Context(), BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Version: new("1.0.0")}, f.Must(app.Load(paths.New("testdata/dummy-app"))))
		require.ErrorIs(t, err, ErrVersionNotUpdatable)
	})

	t.Run("fails if brick is present into the index but not in the app ", func(t *testing.T) {
		err = brickService.BrickUpdate(t.Context(), BrickCreateUpdateRequest{ID: "arduino:dbstorage_sqlstore"}, f.Must(app.Load(paths.New("testdata/dummy-app"))))
		require.Error(t, err)
		require.Equal(t, "brick \"arduino:dbstorage_sqlstore\" not found into the bricks of the app", err.Error())
	})

	t.Run("fails if the updated variable is not present in the brick definition", func(t *testing.T) {
		req := BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Variables: map[string]string{
			"NON_EXISTING_VARIABLE": "some-value",
		}}
		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(paths.New("testdata/dummy-app"))))
		require.Error(t, err)
		require.Equal(t, "variable \"NON_EXISTING_VARIABLE\" does not exist on brick \"arduino:arduino_cloud\"", err.Error())
	})

	// TODO: allow to set an empty "" variable
	t.Run("fails if a required variable is set empty", func(t *testing.T) {
		req := BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Variables: map[string]string{
			"ARDUINO_DEVICE_ID": "",
			"ARDUINO_SECRET":    "a-secret-a",
		}}
		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(paths.New("testdata/dummy-app"))))
		require.Error(t, err)
		require.Equal(t, "required variable \"ARDUINO_DEVICE_ID\" cannot be empty", err.Error())
	})

	t.Run("allow updating only one mandatory variable among two", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-temp")
		err := tempDummyApp.RemoveAll()
		require.Nil(t, err)
		require.Nil(t, paths.New("testdata/dummy-app").CopyDirTo(tempDummyApp))

		req := BrickCreateUpdateRequest{ID: "arduino:arduino_cloud", Variables: map[string]string{
			"ARDUINO_SECRET": "a-secret-a",
		}}
		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(tempDummyApp)))
		require.NoError(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, "arduino:arduino_cloud", after.Descriptor.Bricks[0].ID)
		require.Equal(t, "", after.Descriptor.Bricks[0].Variables["ARDUINO_DEVICE_ID"])
		require.Equal(t, "a-secret-a", after.Descriptor.Bricks[0].Variables["ARDUINO_SECRET"])
	})

	t.Run("update a single variables of a brick correctly", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-temp")
		require.Nil(t, tempDummyApp.RemoveAll())
		require.Nil(t, paths.New("testdata/dummy-app").CopyDirTo(tempDummyApp))
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
		require.Nil(t, err)
		brickService := NewService(NoModelLookup, loader)

		deviceID := "updated-device-id"
		secret := "updated-secret"
		req := BrickCreateUpdateRequest{
			ID: "arduino:arduino_cloud",
			Variables: map[string]string{
				"ARDUINO_DEVICE_ID": deviceID,
				"ARDUINO_SECRET":    secret,
			},
		}

		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(tempDummyApp)))
		require.Nil(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, "arduino:arduino_cloud", after.Descriptor.Bricks[0].ID)
		require.Equal(t, deviceID, after.Descriptor.Bricks[0].Variables["ARDUINO_DEVICE_ID"])
		require.Equal(t, secret, after.Descriptor.Bricks[0].Variables["ARDUINO_SECRET"])
	})

	t.Run("update a single variable correctly", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-for-update-temp")
		require.Nil(t, tempDummyApp.RemoveAll())
		require.Nil(t, paths.New("testdata/dummy-app-for-update").CopyDirTo(tempDummyApp))
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
		require.Nil(t, err)
		brickService := NewService(NoModelLookup, loader)

		secret := "updated-the-secret"
		req := BrickCreateUpdateRequest{
			ID: "arduino:arduino_cloud",
			Variables: map[string]string{
				// the ARDUINO_DEVICE_ID is already configured int the app.yaml
				"ARDUINO_SECRET": secret,
			},
		}

		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(tempDummyApp)))
		require.Nil(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, "arduino:arduino_cloud", after.Descriptor.Bricks[0].ID)
		require.Equal(t, "i-am-a-device-id", after.Descriptor.Bricks[0].Variables["ARDUINO_DEVICE_ID"])
		require.Equal(t, secret, after.Descriptor.Bricks[0].Variables["ARDUINO_SECRET"])
	})

	t.Run("update a custom model definition in a brick", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-for-model-temp")
		require.Nil(t, tempDummyApp.RemoveAll())
		require.Nil(t, paths.New("testdata/dummy-app-for-model").CopyDirTo(tempDummyApp))
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
		require.NoError(t, err)
		modelsIndex, err := modelsindex.Load(unoQPlatform, paths.New("testdata"), paths.New("not_exixsting_path"), paths.New("not_exixsting_path"), nil, config.Configuration{})
		require.NoError(t, err)
		brickService := NewService(modelsOf(modelsIndex), loader)

		modelPath := "/home/arduino/.arduino-bricks/ei-model-123-1/model.eim"
		modelId := "ei-model-123-1"
		brickId := "arduino:brick-with-custom-model"
		req := BrickCreateUpdateRequest{
			ID:    brickId,
			Model: new(modelId),
			Variables: map[string]string{
				"EI_OBJ_DETECTION_MODEL": modelId,
				"CUSTOM_MODEL_PATH":      modelPath,
			},
		}

		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(tempDummyApp)))
		require.Nil(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, brickId, after.Descriptor.Bricks[0].ID)
		require.Equal(t, modelId, after.Descriptor.Bricks[0].Model)
		require.Equal(t, modelId, after.Descriptor.Bricks[0].Variables["EI_OBJ_DETECTION_MODEL"])
		require.Equal(t, modelPath, after.Descriptor.Bricks[0].Variables["CUSTOM_MODEL_PATH"])
	})

	// The handlers decode the wire form, so the service is handed a plain id. app.yaml is
	// authored by hand and has no encoding rule, so that is what has to land there.
	t.Run("store the model's own id", func(t *testing.T) {
		tempDummyApp := paths.New("testdata/dummy-app-for-model-temp")
		require.Nil(t, tempDummyApp.RemoveAll())
		require.Nil(t, paths.New("testdata/dummy-app-for-model").CopyDirTo(tempDummyApp))
		loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
		require.NoError(t, err)
		modelsIndex, err := modelsindex.Load(unoQPlatform, paths.New("testdata"), paths.New("not_exixsting_path"), paths.New("not_exixsting_path"), nil, config.Configuration{})
		require.NoError(t, err)
		brickService := NewService(modelsOf(modelsIndex), loader)

		modelID := "ei-model-123-1"
		req := BrickCreateUpdateRequest{
			ID:    "arduino:brick-with-custom-model",
			Model: new(modelID),
		}

		err = brickService.BrickUpdate(t.Context(), req, f.Must(app.Load(tempDummyApp)))
		require.Nil(t, err)

		after, err := app.Load(tempDummyApp)
		require.Nil(t, err)
		require.Len(t, after.Descriptor.Bricks, 1)
		require.Equal(t, modelID, after.Descriptor.Bricks[0].Model, "app.yaml must never hold an encoded id")
	})

}

func TestGetBrickInstanceVariableDetails(t *testing.T) {
	tests := []struct {
		name                    string
		brick                   *bricksindex.Brick
		userVariables           map[string]string
		expectedConfigVariables []BrickConfigVariable
		expectedVariableMap     map[string]string
	}{
		{
			name: "variable is present in the map",
			brick: &bricksindex.Brick{
				Variables: []bricksindex.BrickVariable{
					{Name: "VAR1", Description: "desc"},
				},
			},
			userVariables: map[string]string{"VAR1": "value1"},
			expectedConfigVariables: []BrickConfigVariable{
				{Name: "VAR1", Value: "value1", Description: "desc", Required: true},
			},
			expectedVariableMap: map[string]string{"VAR1": "value1"},
		},
		{
			name: "variable not present in the map",
			brick: &bricksindex.Brick{
				Variables: []bricksindex.BrickVariable{
					{Name: "VAR1", Description: "desc"},
				},
			},
			userVariables: map[string]string{},
			expectedConfigVariables: []BrickConfigVariable{
				{Name: "VAR1", Value: "", Description: "desc", Required: true},
			},
			expectedVariableMap: map[string]string{"VAR1": ""},
		},
		{
			name: "variable with default value",
			brick: &bricksindex.Brick{
				Variables: []bricksindex.BrickVariable{
					{Name: "VAR1", DefaultValue: "default", Description: "desc"},
				},
			},
			userVariables: map[string]string{},
			expectedConfigVariables: []BrickConfigVariable{
				{Name: "VAR1", Value: "default", Description: "desc", Required: false},
			},
			expectedVariableMap: map[string]string{"VAR1": "default"},
		},
		{
			name: "multiple variables",
			brick: &bricksindex.Brick{
				Variables: []bricksindex.BrickVariable{
					{Name: "VAR1", Description: "desc1"},
					{Name: "VAR2", DefaultValue: "def2", Description: "desc2"},
				},
			},
			userVariables: map[string]string{"VAR1": "v1"},
			expectedConfigVariables: []BrickConfigVariable{
				{Name: "VAR1", Value: "v1", Description: "desc1", Required: true},
				{Name: "VAR2", Value: "def2", Description: "desc2", Required: false},
			},
			expectedVariableMap: map[string]string{"VAR1": "v1", "VAR2": "def2"},
		},
		{
			name:                    "no variables",
			brick:                   &bricksindex.Brick{Variables: []bricksindex.BrickVariable{}},
			userVariables:           map[string]string{},
			expectedConfigVariables: []BrickConfigVariable{},
			expectedVariableMap:     map[string]string{},
		},
		{
			name: "hidden variables",
			brick: &bricksindex.Brick{Variables: []bricksindex.BrickVariable{
				{Name: "HIDDEN_VAR", DefaultValue: "i-am-hidden", Description: "a-hidden-variable", Hidden: true},
				{Name: "VISIBLE_VAR", DefaultValue: "i-am-visible", Description: "a-visible-variable", Hidden: false},
				{Name: "VISIBLE_VAR_WITH_MISSING", DefaultValue: "i-am-visible-if-missing-hidden", Description: "a-visible-variable"},
			}},
			userVariables: map[string]string{},
			expectedConfigVariables: []BrickConfigVariable{
				{Name: "VISIBLE_VAR", Value: "i-am-visible", Description: "a-visible-variable", Required: false},
				{Name: "VISIBLE_VAR_WITH_MISSING", Value: "i-am-visible-if-missing-hidden", Description: "a-visible-variable", Required: false},
			},
			expectedVariableMap: map[string]string{"VISIBLE_VAR": "i-am-visible", "VISIBLE_VAR_WITH_MISSING": "i-am-visible-if-missing-hidden"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actualVariableMap, actualConfigVariables := getInstanceBrickConfigVariableDetails(tt.brick, tt.userVariables)
			require.Equal(t, tt.expectedVariableMap, actualVariableMap)
			require.Equal(t, tt.expectedConfigVariables, actualConfigVariables)
		})
	}
}

func TestBricksDetails(t *testing.T) {
	tmpDir := t.TempDir()
	appsDir := filepath.Join(tmpDir, "ArduinoApps")
	dataDir := filepath.Join(tmpDir, "Data")
	assetsDir := filepath.Join(dataDir, "assets")

	require.NoError(t, os.MkdirAll(appsDir, 0755))
	require.NoError(t, os.MkdirAll(assetsDir, 0755))

	brickYaml := filepath.Join(assetsDir, "bricks-list.yaml")
	require.NoError(t, os.WriteFile(brickYaml, []byte(`
bricks:
- id: arduino:object_detection
  name: Object Detection
  author: Arduino
  description: Detect objects in images using a pre-trained model
  model_name: yolox-object-detection
  mount_devices_into_container: true
  ports: ["8000"]
  category: video
  variables:
  - name: EI_OBJ_DETECTION_MODEL
    description: path to the model file
    default_value: default_path
  - name: CUSTOM_MODEL_PATH
    description: path to the custom model directory
    default_value: /home/arduino/.arduino-bricks/models
- id: arduino:weather_forecast
  name: Weather Forecast
  author: Arduino
  category:  "miscellaneous"
  model_name: ""
- id: arduino:one_model_brick
  name: one model brick
  author: Arduino
  category:  "miscellaneous"
  model_name: ""
  `), 0600))

	t.Setenv("ARDUINO_APP_CLI__APPS_DIR", appsDir)
	t.Setenv("ARDUINO_APP_CLI__DATA_DIR", dataDir)

	cfg, err := config.NewFromEnv()
	require.NoError(t, err)

	// Add two one_model_brick CodeExamples as testacase
	brick01Dir := cfg.ExamplesBaseDir().Join("bricks").Join("arduino", "one_model_brick", "01_example")
	require.NoError(t, brick01Dir.Join("python").MkdirAll())
	brick02Dir := cfg.ExamplesBaseDir().Join("bricks").Join("arduino", "one_model_brick", "02_example")
	require.NoError(t, brick02Dir.Join("python").MkdirAll())

	// Create required files to load the app
	require.NoError(t, brick01Dir.Join("python", "main.py").Truncate())
	require.NoError(t, brick02Dir.Join("python", "main.py").Truncate())
	require.NoError(t, brick01Dir.Join("app.yaml").Truncate())
	require.NoError(t, brick02Dir.Join("app.yaml").Truncate())

	for _, brick := range []string{"object_detection", "weather_forecast", "one_model_brick"} {
		createFakeBrickAssets(t, assetsDir, brick)
	}
	createFakeApp(t, appsDir)

	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New(assetsDir), nil, nil)
	require.NoError(t, err)

	mIndex := &modelsindex.ModelsIndex{
		InternalModels: []modelsindex.AIModel{

			{
				ID:          "yolox-object-detection",
				Name:        "General purpose object detection - YoloX",
				Description: "General purpose object detection...",
				Bricks:      []modelsindex.BrickConfig{{ID: "arduino:object_detection"}, {ID: "arduino:video_object_detection"}},
			},
			{
				ID:     "face-detection",
				Name:   "Lightweight-Face-Detection",
				Bricks: []modelsindex.BrickConfig{{ID: "arduino:object_detection"}, {ID: "arduino:video_object_detection"}, {ID: "arduino:one_model_brick"}},
			},
		}}

	svc := &Service{
		bricksLoader: loader,
		models:       modelsOf(mIndex),
	}
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	t.Run("Brick Not Found", func(t *testing.T) {
		res, err := svc.BricksDetails(t.Context(), "arduino:non_existing", idProvider, cfg, unoQPlatform)
		require.Error(t, err)
		require.Equal(t, ErrBrickNotFound, err)
		require.Empty(t, res.ID)
	})

	t.Run("Success - Full Details - multiple models", func(t *testing.T) {
		expectConfigVariables := []BrickConfigVariable{
			{
				Name:        "EI_OBJ_DETECTION_MODEL",
				Value:       "default_path",
				Description: "path to the model file",
				Required:    false,
			},
			{
				Name:        "CUSTOM_MODEL_PATH",
				Value:       "/home/arduino/.arduino-bricks/models",
				Description: "path to the custom model directory",
				Required:    false,
			},
		}

		res, err := svc.BricksDetails(t.Context(), "arduino:object_detection", idProvider, cfg, unoQPlatform)
		require.NoError(t, err)

		require.Equal(t, "arduino:object_detection", res.ID)
		require.Equal(t, "Object Detection", res.Name)
		require.Equal(t, "Arduino", res.Author)
		require.Equal(t, bricksindex.BuiltIn, res.Source)
		require.Equal(t, "arduino", res.Namespace)
		require.Empty(t, res.Versions)
		require.Contains(t, res.Variables, "EI_OBJ_DETECTION_MODEL")
		require.Equal(t, "default_path", res.Variables["EI_OBJ_DETECTION_MODEL"].DefaultValue)
		require.Equal(t, "# Documentation", res.Readme)
		require.Contains(t, res.ApiDocsPath, filepath.Join("arduino", "app_bricks", "object_detection", "API.md"))
		require.Len(t, res.UsedByApps, 1)
		require.Equal(t, "My App", res.UsedByApps[0].Name)
		require.NotEmpty(t, res.UsedByApps[0].ID)
		require.Len(t, res.CompatibleModels, 2)
		require.Equal(t, models.EncodeModelID("yolox-object-detection"), res.CompatibleModels[0].ID)
		require.Equal(t, "General purpose object detection - YoloX", res.CompatibleModels[0].Name)
		require.Equal(t, "General purpose object detection...", res.CompatibleModels[0].Description)
		require.Equal(t, models.EncodeModelID("face-detection"), res.CompatibleModels[1].ID)
		require.Equal(t, "Lightweight-Face-Detection", res.CompatibleModels[1].Name)
		require.Equal(t, "", res.CompatibleModels[1].Description)
		require.Len(t, res.ConfigVariables, 2)
		require.Equal(t, expectConfigVariables, res.ConfigVariables)
	})

	t.Run("Success - Full Details - no models", func(t *testing.T) {
		res, err := svc.BricksDetails(t.Context(), "arduino:weather_forecast", idProvider, cfg, unoQPlatform)
		require.NoError(t, err)

		require.Equal(t, "arduino:weather_forecast", res.ID)
		require.Equal(t, "Weather Forecast", res.Name)
		require.Equal(t, "Arduino", res.Author)
		require.Equal(t, bricksindex.BuiltIn, res.Source)
		require.Empty(t, res.Versions)
		require.Empty(t, res.Variables)
		require.Equal(t, "# Documentation", res.Readme)
		require.Contains(t, res.ApiDocsPath, filepath.Join("arduino", "app_bricks", "weather_forecast", "API.md"))
		require.Len(t, res.UsedByApps, 1)
		require.Equal(t, "My App", res.UsedByApps[0].Name)
		require.NotEmpty(t, res.UsedByApps[0].ID)
		require.Len(t, res.CompatibleModels, 0)
		require.Empty(t, res.ConfigVariables)
	})

	t.Run("Success - Full Details - one model", func(t *testing.T) {
		res, err := svc.BricksDetails(t.Context(), "arduino:one_model_brick", idProvider, cfg, unoQPlatform)
		require.NoError(t, err)

		require.Equal(t, "arduino:one_model_brick", res.ID)
		require.Equal(t, "one model brick", res.Name)
		require.Len(t, res.CompatibleModels, 1)
		require.Equal(t, models.EncodeModelID("face-detection"), res.CompatibleModels[0].ID)
		require.Equal(t, "Lightweight-Face-Detection", res.CompatibleModels[0].Name)
		require.Equal(t, "", res.CompatibleModels[0].Description)
		require.Empty(t, res.ConfigVariables)
		require.Empty(t, res.Variables)
	})

	t.Run("Success - Brick Code example", func(t *testing.T) {
		res, err := svc.BricksDetails(t.Context(), "arduino:one_model_brick", idProvider, cfg, unoQPlatform)
		require.NoError(t, err)

		require.Equal(t, "arduino:one_model_brick", res.ID)
		require.Equal(t, "one model brick", res.Name)
		require.Len(t, res.CompatibleModels, 1)
		require.Len(t, res.CodeExamples, 2)
		require.Equal(t, models.EncodeModelID("face-detection"), res.CompatibleModels[0].ID)
		require.Equal(t, "Lightweight-Face-Detection", res.CompatibleModels[0].Name)
		require.Equal(t, "", res.CompatibleModels[0].Description)
		require.Empty(t, res.ConfigVariables)
		require.Empty(t, res.Variables)
	})

}

func createFakeBrickAssets(t *testing.T, assetsDir, brick string) {
	t.Helper()

	readmeDir := filepath.Join(assetsDir, "docs", "arduino", brick)
	require.NoError(t, os.MkdirAll(readmeDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(readmeDir, "README.md"),
		[]byte("# Documentation"), 0600))

	brickExDir := filepath.Join(assetsDir, "examples", "arduino", brick)
	require.NoError(t, os.MkdirAll(brickExDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(brickExDir, "blink.ino"),
		[]byte("void setup() {}"), 0600))

	apiDocsDir := filepath.Join(assetsDir, "api-docs", "arduino", "app_bricks", brick)
	require.NoError(t, os.MkdirAll(apiDocsDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(apiDocsDir, "API.md"), []byte("# API"), 0600))
}

func createFakeApp(t *testing.T, appsDir string) {
	t.Helper()
	myAppDir := filepath.Join(appsDir, "MyApp")
	require.NoError(t, os.MkdirAll(myAppDir, 0755))

	appYamlContent := `
name: My App
bricks:
  - arduino:object_detection:
  - arduino:weather_forecast:
`
	require.NoError(t, os.WriteFile(filepath.Join(myAppDir, "app.yaml"), []byte(appYamlContent), 0600))
	pythonDir := filepath.Join(myAppDir, "python")
	require.NoError(t, os.MkdirAll(pythonDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(pythonDir, "main.py"), []byte("print('hello')"), 0600))
}

func TestAppBrickInstanceModelsDetails(t *testing.T) {

	brickYamlContent := `
bricks:
- id: arduino:object_detection
  name: Object Detection
  author: Arduino
  model_name: yolox-object-detection
  category: video
  variables:
  - name: EI_OBJ_DETECTION_MODEL
    description: path to the model file
    default_value: default_path
  - name: CUSTOM_MODEL_PATH
    description: path to the custom model directory
    default_value: /home/arduino/.arduino-bricks/models
- id: arduino:weather_forecast
  name: Weather Forecast
  author: Arduino
  description: Get the weather forecast
  category:  "miscellaneous"
  model_name: ""
`
	tmpDir := t.TempDir()
	brickYamlPath := filepath.Join(tmpDir, "bricks-list.yaml")
	require.NoError(t, os.WriteFile(brickYamlPath, []byte(brickYamlContent), 0600))

	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New(tmpDir), nil, nil)
	require.NoError(t, err)

	mIndex := &modelsindex.ModelsIndex{
		InternalModels: []modelsindex.AIModel{

			{
				ID:          "yolox-object-detection",
				Name:        "General purpose object detection - YoloX",
				Description: "General purpose object detection...",
				Bricks:      []modelsindex.BrickConfig{{ID: "arduino:object_detection"}, {ID: "arduino:video_object_detection"}},
			},
			{
				ID:     "face-detection",
				Name:   "Lightweight-Face-Detection",
				Bricks: []modelsindex.BrickConfig{{ID: "arduino:object_detection"}, {ID: "arduino:video_object_detection"}},
			},
		}}

	svc := &Service{
		bricksLoader: loader,
		models:       modelsOf(mIndex),
	}

	tests := []struct {
		name          string
		app           *app.ArduinoApp
		brickID       string
		expectedError string
		validate      func(*testing.T, AppBrickInstanceDetails)
	}{
		{
			name:    "Brick not found in global Index",
			brickID: "arduino:non_existent_brick",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{Bricks: []app.Brick{}},
			},
			expectedError: "brick not found",
		},
		{
			name:    "Brick found in Index but not added to App",
			brickID: "arduino:object_detection",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{ID: "arduino:weather_forecast"},
					},
				},
			},
			expectedError: "brick arduino:object_detection not added in the app",
		},
		{
			name:    "Success - Standard Brick without Model",
			brickID: "arduino:weather_forecast",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{ID: "arduino:weather_forecast"},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstanceDetails) {
				require.Equal(t, "arduino:weather_forecast", res.ID)
				require.Equal(t, "Weather Forecast", res.Name)
				require.Equal(t, "Get the weather forecast", res.Description)
				require.Equal(t, "installed", res.Status)
				require.Empty(t, res.ModelID)
				require.Empty(t, res.CompatibleModels)
				require.False(t, res.RequireModel)
			},
		},
		{
			name:    "Success - Brick with Default Model",
			brickID: "arduino:object_detection",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{
							ID: "arduino:object_detection",
						},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstanceDetails) {
				require.Equal(t, "arduino:object_detection", res.ID)
				require.Equal(t, models.EncodeModelID("yolox-object-detection"), res.ModelID)
				require.Len(t, res.CompatibleModels, 2)
				require.Equal(t, models.EncodeModelID("yolox-object-detection"), res.CompatibleModels[0].ID)
				require.Equal(t, models.EncodeModelID("face-detection"), res.CompatibleModels[1].ID)
				require.True(t, res.RequireModel)
			},
		},
		{
			name:    "Success - Brick with Overridden Model in App",
			brickID: "arduino:object_detection",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{
							ID:    "arduino:object_detection",
							Model: "face-detection",
						},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstanceDetails) {
				require.Equal(t, "arduino:object_detection", res.ID)
				require.Equal(t, models.EncodeModelID("face-detection"), res.ModelID)
				require.Len(t, res.CompatibleModels, 2)
				require.Equal(t, models.EncodeModelID("yolox-object-detection"), res.CompatibleModels[0].ID)
				require.Equal(t, models.EncodeModelID("face-detection"), res.CompatibleModels[1].ID)
				require.True(t, res.RequireModel)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := svc.AppBrickInstanceDetails(t.Context(), tt.app, tt.brickID)

			if tt.expectedError != "" {
				require.Error(t, err)
				require.Equal(t, err.Error(), tt.expectedError)
				return
			}

			require.NoError(t, err)
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

func TestAppBrickInstancesList(t *testing.T) {
	bricksYaml := `bricks:
- id: arduino:weather_forecast
  name: Weather Forecast
  author: Arduino
  description: Get the weather forecast
  category: miscellaneous
  variables: []
- id: arduino:object_detection
  name: Object Detection
  author: Arduino
  category: video
  model_name: yolox-object-detection
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/models
    description: path to the custom model directory
  - name: EI_OBJ_DETECTION_MODEL
    default_value: /models/ootb/ei/yolo-x-nano.eim
    description: path to the model file
- id: arduino:audio_classification
  name: Audio Classification
  author: Arduino
  category: audio
  model_name: glass-breaking
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/models
  - name: EI_AUDIO_CLASSIFICATION_MODEL
    default_value: /models/ootb/ei/glass-breaking.eim
- id: arduino:streamlit_ui
  name: WebUI - Streamlit
  author: Arduino
  category: ui
  ports:
  - "7000"
  - "8000"
- id: arduino:with-hidden-vars
  name: I have some hidden variables
  author: Arduino
  variables:
  - name: HIDDEN_VAR
    default_value: /i/am/hidden
    hidden: true
  - name: VISIBLE_VAR
    default_value: /i/am/visible
  - name: VISIBLE_VAR_IF_MISSING
    default_value: /i/am/visible
    hidden: false
- id: arduino:brick-with-boards
  supported_boards:
  - ventunoq
  model_name: face-detection
  model_by_boards:
  - platform: ventunoq
    model: a-model-for-ventunoq
`

	tmpDir := t.TempDir()
	brickYamlPath := filepath.Join(tmpDir, "bricks-list.yaml")
	require.NoError(t, os.WriteFile(brickYamlPath, []byte(bricksYaml), 0600))

	modelsIdx := &modelsindex.ModelsIndex{
		InternalModels: []modelsindex.AIModel{
			{
				ID:          "yolox-object-detection",
				Name:        "General purpose object detection - YoloX",
				Description: "a-model-description",
				Bricks:      []modelsindex.BrickConfig{{ID: "arduino:object_detection"}},
			},
			{
				ID:     "face-detection",
				Name:   "Lightweight-Face-Detection",
				Bricks: []modelsindex.BrickConfig{{ID: "arduino:object_detection"}},
			},
			{
				ID:     "a-model-for-ventunoq",
				Name:   "A model for ventunoq",
				Bricks: []modelsindex.BrickConfig{{ID: "arduino:brick-with-boards"}},
			},
		},
	}

	tests := []struct {
		name          string
		app           *app.ArduinoApp
		platform      platform.Platform
		expectedError string
		validate      func(*testing.T, AppBrickInstancesResult)
	}{
		{
			name: "Brick not found in Index",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{ID: "arduino:Non-Existent-Brick"},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 1)
				brick := res.BrickInstances[0]

				require.Equal(t, "arduino:Non-Existent-Brick", brick.ID)
				require.Equal(t, "arduino:Non-Existent-Brick", brick.Name)
				require.Equal(t, "not_found", brick.Status)
			},
		},
		{
			name: "Third-party brick not in the remote index",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{ID: "arduino:non_existent_brick"},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Equal(t, []AppBrickInstanceListItem{{
					ID:     "arduino:non_existent_brick",
					Name:   "arduino:non_existent_brick",
					Status: "not_found",
				}}, res.BrickInstances)
			},
		},
		{
			name: "Success - Empty App",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Empty(t, res.BrickInstances)
			},
		},
		{
			name: "Success - Simple Brick",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{ID: "arduino:weather_forecast"},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 1)
				brick := res.BrickInstances[0]

				require.Equal(t, "arduino:weather_forecast", brick.ID)
				require.Equal(t, "Weather Forecast", brick.Name)
				require.Equal(t, "Get the weather forecast", brick.Description)
				require.Equal(t, "miscellaneous", brick.Category)
				require.Equal(t, "installed", brick.Status)
				require.Equal(t, "Arduino", brick.Author)
				require.False(t, brick.RequireModel)
				require.Empty(t, brick.ModelID)
			},
		},
		{
			name: "Success - Brick with Model Configured",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{
							ID:    "arduino:object_detection",
							Model: "face-detection", // default model overridden
							Variables: map[string]string{
								"CUSTOM_MODEL_PATH": "/custom/path",
							},
						},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 1)
				brick := res.BrickInstances[0]

				require.Equal(t, "arduino:object_detection", brick.ID)
				require.Equal(t, "video", brick.Category)
				require.True(t, brick.RequireModel)
				require.Equal(t, models.EncodeModelID("face-detection"), brick.ModelID)
				require.Empty(t, brick.CompatibleModels, "the list must not populate compatible models, it's deprecated there")

				foundCustom := false
				for _, v := range brick.ConfigVariables {
					if v.Name == "CUSTOM_MODEL_PATH" {
						require.Equal(t, "/custom/path", v.Value)
						foundCustom = true
					}
				}
				require.True(t, foundCustom, "Variable CUSTOM_MODEL_PATH should be present and overridden")
			},
		},
		{
			name: "Success - Brick using brick default model",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{
							ID: "arduino:object_detection",
						},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 1)
				brick := res.BrickInstances[0]

				require.Equal(t, "arduino:object_detection", brick.ID)
				require.True(t, brick.RequireModel)
				require.Equal(t, models.EncodeModelID("yolox-object-detection"), brick.ModelID)
				require.Empty(t, brick.CompatibleModels, "the list must not populate compatible models, it's deprecated there")
			},
		},
		{
			name: "Success - Brick uses board-specific model from platform",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{
							ID: "arduino:brick-with-boards",
						},
					},
				},
			},
			platform: platform.Platform{BoardName: "ventunoq"},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 1)
				brick := res.BrickInstances[0]

				require.Equal(t, "arduino:brick-with-boards", brick.ID)
				require.True(t, brick.RequireModel)
				require.Equal(t, models.EncodeModelID("a-model-for-ventunoq"), brick.ModelID)
				require.Empty(t, brick.CompatibleModels, "the list must not populate compatible models, it's deprecated there")
			},
		},
		{
			name: "Success - Multiple Bricks",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{ID: "arduino:streamlit_ui"},
						{ID: "arduino:audio_classification", Model: "glass-breaking"},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 2)

				// Brick 1: Streamlit UI
				b1 := res.BrickInstances[0]
				require.Equal(t, "arduino:streamlit_ui", b1.ID)
				require.Equal(t, "WebUI - Streamlit", b1.Name)
				require.Equal(t, "Arduino", b1.Author)
				require.Equal(t, "ui", b1.Category)
				require.Equal(t, "installed", b1.Status)
				require.Equal(t, "", b1.ModelID)
				require.Empty(t, b1.Variables)
				require.Empty(t, b1.ConfigVariables)
				require.False(t, b1.RequireModel)

				// Brick 2: Audio Classification
				b2 := res.BrickInstances[1]
				require.Equal(t, "arduino:audio_classification", b2.ID)
				require.Equal(t, "audio", b2.Category)
				require.True(t, b2.RequireModel)
				require.Equal(t, models.EncodeModelID("glass-breaking"), b2.ModelID)
				require.Equal(t, 2, len(b2.ConfigVariables))
				require.Equal(t, "/home/arduino/.arduino-bricks/models", b2.ConfigVariables[0].Value)
				require.Equal(t, "/models/ootb/ei/glass-breaking.eim", b2.ConfigVariables[1].Value)
			},
		},
		{
			name: "Success - hidden variables are not included",
			app: &app.ArduinoApp{
				Descriptor: app.AppDescriptor{
					Bricks: []app.Brick{
						{
							ID: "arduino:with-hidden-vars",
							Variables: map[string]string{
								"HIDDEN_VAR":  "/this/is/a/new/hidden/value",
								"VISIBLE_VAR": "/this/is/a/new/visible/value",
							},
						},
					},
				},
			},
			validate: func(t *testing.T, res AppBrickInstancesResult) {
				require.Len(t, res.BrickInstances, 1)
				brick := res.BrickInstances[0]
				require.Equal(t, "arduino:with-hidden-vars", brick.ID)
				expected := []BrickConfigVariable{
					{Name: "VISIBLE_VAR", Value: "/this/is/a/new/visible/value"},
					{Name: "VISIBLE_VAR_IF_MISSING", Value: "/i/am/visible"},
				}
				require.Equal(t, expected, brick.ConfigVariables)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loader, err := bricksindex.NewLoader(tt.platform, paths.New(tmpDir), nil, nil)
			require.NoError(t, err)
			svc := &Service{
				bricksLoader: loader,
				models:       modelsOf(modelsIdx),
			}
			result := svc.AppBrickInstancesList(tt.app)
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

func TestAppBrickInstancesOfARelease(t *testing.T) {
	appDir := paths.New(t.TempDir(), "release")
	require.NoError(t, appDir.Join("python").MkdirAll())
	require.NoError(t, appDir.Join("python", "main.py").WriteFile([]byte("")))
	require.NoError(t, appDir.Join("app.yaml").WriteFile([]byte("name: Release\nbricks:\n- acme:hello:\n    version: 1.0.0\n")))
	require.NoError(t, appDir.Join(app.ReleaseManifestFileName).WriteFile([]byte("name: Release\n")))
	require.NoError(t, appDir.Join(".cache").MkdirAll())
	require.NoError(t, appDir.Join(".cache", "frozen-bricks-config.yaml").WriteFile([]byte(
		"bricks:\n  - id: acme:hello\n    name: Hello\n    version: 1.0.0\n    variables:\n      - name: GREETING\n        default_value: hi\n")))
	a, err := app.Load(appDir)
	require.NoError(t, err)
	require.True(t, a.IsRelease())

	bricksDir := paths.New(t.TempDir())
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), bricksDir, nil)
	require.NoError(t, err)
	svc := NewService(NoModelLookup, loader)

	// Before the prepare the brick is not installed, but the release knows it: it can be configured.
	list := svc.AppBrickInstancesList(&a).BrickInstances
	require.Len(t, list, 1)
	require.Equal(t, "not_installed", list[0].Status)
	require.Equal(t, "Hello", list[0].Name)
	require.Equal(t, []BrickConfigVariable{{Name: "GREETING", Value: "hi"}}, list[0].ConfigVariables)
	details, err := svc.AppBrickInstanceDetails(t.Context(), &a, "acme:hello")
	require.NoError(t, err)
	require.Equal(t, "not_installed", details.Status)
	require.Equal(t, "Hello", details.Name)
	require.Equal(t, []BrickConfigVariable{{Name: "GREETING", Value: "hi"}}, details.ConfigVariables)

	// Once the prepare installs it, it is installed.
	dir := bricksDir.Join("acme", "hello", "1.0.0", "src", "acme", "hello")
	require.NoError(t, dir.MkdirAll())
	require.NoError(t, dir.Join("brick_config.yaml").WriteFile([]byte("id: acme:hello\nname: Hello\n")))
	require.Equal(t, "installed", svc.AppBrickInstancesList(&a).BrickInstances[0].Status)
	details, err = svc.AppBrickInstanceDetails(t.Context(), &a, "acme:hello")
	require.NoError(t, err)
	require.Equal(t, "installed", details.Status)
}

func TestAppBrickInstancesThirdParty(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	writeInstalled := func(version, variable, author, license string) {
		dir := bricksDir.Join("acme", "weather", version, "src", "acme", "weather")
		require.NoError(t, dir.MkdirAll())
		config := "id: acme:weather\nname: Weather " + version + "\n"
		config += "license: " + license + "\nbrick_repo: https://github.com/acme/weather-" + version + "\n"
		if author != "" {
			config += "author: " + author + "\n"
		}
		config += "description: Weather " + version + " forecast\nvariables:\n  - name: " + variable + "\n    default_value: x\n"
		require.NoError(t, dir.Join("brick_config.yaml").WriteFile([]byte(config)))
	}
	writeInstalled("1.0.0", "CITY", "ACME Weather", "MIT")
	writeInstalled("2.0.0", "LOCATION", "", "Apache-2.0")

	// acme:radio is not in the remote index.
	remoteDir := writeRemoteIndex(t, []bricksindex.RemoteBrick{
		{ID: "acme:audio", Namespace: "acme", Author: "ACME Audio", Name: "Audio", Description: "Plays audio", RepoURL: "https://github.com/acme/audio", License: "MPL-2.0"},
	})
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), bricksDir, remoteDir)
	require.NoError(t, err)
	svc := NewService(NoModelLookup, loader)

	a := &app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{
		{ID: "acme:weather", Version: "1.0.0"},
		{ID: "acme:audio", Version: "1.2.0"},
		{ID: "acme:radio"},
		{ID: "arduino:dbstorage_sqlstore", Version: "1.0.0"},
	}}}

	t.Run("list", func(t *testing.T) {
		got := f.Map(svc.AppBrickInstancesList(a).BrickInstances, func(b AppBrickInstanceListItem) string {
			return b.ID + "@" + b.Version + " " + b.Name + " " + b.Status
		})
		require.Equal(t, []string{
			"acme:weather@1.0.0 Weather 1.0.0 installed",
			"acme:audio@1.2.0 Audio not_installed",                                  // the name in the remote index
			"acme:radio@ acme:radio not_found",                                      // not in the remote index: named after its id
			"arduino:dbstorage_sqlstore@1.0.0 arduino:dbstorage_sqlstore not_found", // a built-in brick cannot be pinned
		}, got)
		require.Equal(t, []BrickConfigVariable{{Name: "CITY", Value: "x"}}, svc.AppBrickInstancesList(a).BrickInstances[0].ConfigVariables)
	})

	t.Run("list descriptions", func(t *testing.T) {
		got := f.Map(svc.AppBrickInstancesList(a).BrickInstances, func(b AppBrickInstanceListItem) string { return b.Description })
		require.Equal(t, []string{
			"Weather 1.0.0 forecast", // of the pinned version
			"Plays audio",            // not installed: from the remote index
			"",                       // not in the remote index
			"",                       // not found
		}, got)
	})

	t.Run("list sources", func(t *testing.T) {
		got := f.Map(svc.AppBrickInstancesList(a).BrickInstances, func(b AppBrickInstanceListItem) bricksindex.Source { return b.Source })
		require.Equal(t, []bricksindex.Source{
			bricksindex.Index, // installed from the index
			bricksindex.Index, // not installed
			"",                // not in the remote index
			"",                // not found
		}, got)
	})

	t.Run("list authors", func(t *testing.T) {
		got := f.Map(svc.AppBrickInstancesList(a).BrickInstances, func(b AppBrickInstanceListItem) string { return b.Author })
		require.Equal(t, []string{
			"ACME Weather", // installed: from its brick_config.yaml, not the namespace
			"ACME Audio",   // not installed: from the remote index
			"",             // not in the remote index
			"",             // not found
		}, got)
	})

	t.Run("list licenses and repositories", func(t *testing.T) {
		got := f.Map(svc.AppBrickInstancesList(a).BrickInstances, func(b AppBrickInstanceListItem) string { return b.License + " " + b.RepoURL })
		require.Equal(t, []string{
			"MIT https://github.com/acme/weather-1.0.0", // of the pinned version
			"MPL-2.0 https://github.com/acme/audio",     // not installed: from the remote index
			" ",                                         // not in the remote index
			" ",                                         // not found
		}, got)
	})

	t.Run("author of an installed brick without one in its brick_config.yaml", func(t *testing.T) {
		a := &app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "acme:weather", Version: "2.0.0"}}}}
		require.Empty(t, svc.AppBrickInstancesList(a).BrickInstances[0].Author)
		res, err := svc.AppBrickInstanceDetails(t.Context(), a, "acme:weather")
		require.NoError(t, err)
		require.Empty(t, res.Author)
	})

	t.Run("details of the pinned version", func(t *testing.T) {
		res, err := svc.AppBrickInstanceDetails(t.Context(), a, "acme:weather")
		require.NoError(t, err)
		require.Equal(t, "Weather 1.0.0", res.Name)
		require.Equal(t, "ACME Weather", res.Author)
		require.Equal(t, "Weather 1.0.0 forecast", res.Description)
		require.Equal(t, "MIT", res.License)
		require.Equal(t, "https://github.com/acme/weather-1.0.0", res.RepoURL)
		require.Equal(t, "1.0.0", res.Version)
		require.Equal(t, "installed", res.Status)
		require.Equal(t, bricksindex.Index, res.Source)
		require.Equal(t, []BrickConfigVariable{{Name: "CITY", Value: "x"}}, res.ConfigVariables)
	})

	t.Run("details of a brick that is not installed", func(t *testing.T) {
		res, err := svc.AppBrickInstanceDetails(t.Context(), a, "acme:audio")
		require.NoError(t, err)
		require.Equal(t, AppBrickInstanceDetails{
			ID:               "acme:audio",
			Name:             "Audio",
			Author:           "ACME Audio",
			Description:      "Plays audio",
			RepoURL:          "https://github.com/acme/audio",
			License:          "MPL-2.0",
			Status:           "not_installed",
			Source:           bricksindex.Index,
			Version:          "1.2.0",
			CompatibleModels: []AIModel{},
		}, res)
	})

	t.Run("details of a brick that is not in the remote index", func(t *testing.T) {
		res, err := svc.AppBrickInstanceDetails(t.Context(), a, "acme:radio")
		require.NoError(t, err)
		require.Equal(t, AppBrickInstanceDetails{ID: "acme:radio", Name: "acme:radio", Status: "not_found"}, res)
	})

	t.Run("details of a pinned built-in brick", func(t *testing.T) {
		res, err := svc.AppBrickInstanceDetails(t.Context(), a, "arduino:dbstorage_sqlstore")
		require.NoError(t, err)
		require.Equal(t, AppBrickInstanceDetails{ID: "arduino:dbstorage_sqlstore", Name: "arduino:dbstorage_sqlstore", Status: "not_found", Version: "1.0.0"}, res)
	})

	t.Run("update checks the variables against the pinned version", func(t *testing.T) {
		appDir := paths.New(t.TempDir(), "app")
		require.NoError(t, paths.New("testdata/dummy-app").CopyDirTo(appDir))
		require.NoError(t, svc.BrickCreate(t.Context(), BrickCreateUpdateRequest{ID: "acme:weather", Version: new("1.0.0")}, mustEdit(t, appDir)))

		err := svc.BrickUpdate(t.Context(), BrickCreateUpdateRequest{ID: "acme:weather", Variables: map[string]string{"LOCATION": "Turin"}}, f.Must(app.Load(appDir)))
		require.ErrorContains(t, err, `variable "LOCATION" does not exist on brick "acme:weather"`)
		require.NoError(t, svc.BrickUpdate(t.Context(), BrickCreateUpdateRequest{ID: "acme:weather", Variables: map[string]string{"CITY": "Turin"}}, f.Must(app.Load(appDir))))
	})
}

func TestLocalBrickRename(t *testing.T) {
	const sourceApp = "testdata/dummy-app-with-local-brick"
	const tempApp = "testdata/dummy-app-with-local-brick-temp"

	setup := func(t *testing.T) app.Editable {
		t.Helper()
		require.NoError(t, paths.New(tempApp).RemoveAll())
		require.NoError(t, paths.New(sourceApp).CopyDirTo(paths.New(tempApp)))
		t.Cleanup(func() { _ = paths.New(tempApp).RemoveAll() })
		return mustEdit(t, paths.New(tempApp))
	}

	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
	require.NoError(t, err)
	svc := NewService(NoModelLookup, loader)

	t.Run("fails when old and new id are the same", func(t *testing.T) {
		a := setup(t)
		_, err := svc.LocalBrickRename(a, "my-local-brick", "my-local-brick", "My Local Brick")
		require.Error(t, err)
		require.Contains(t, err.Error(), "same as the current one")
	})

	t.Run("fails when brick is in global index (not local)", func(t *testing.T) {
		a := setup(t)
		_, err := svc.LocalBrickRename(a, "arduino:arduino_cloud", "arduino:arduino_cloud_v2", "Arduino Cloud V2")
		require.ErrorIs(t, err, ErrBrickNotLocal)
	})

	t.Run("fails when brick is not found", func(t *testing.T) {
		a := setup(t)
		_, err := svc.LocalBrickRename(a, "non-existing-brick", "new-id", "New Name")
		require.ErrorIs(t, err, ErrBrickNotFound)
	})

	t.Run("fails when new id conflicts with an existing builtin brick", func(t *testing.T) {
		a := setup(t)
		_, err := svc.LocalBrickRename(a, "my-local-brick", "arduino:arduino_cloud", "Arduino Cloud")
		require.ErrorIs(t, err, ErrBrickIDConflict)
	})

	t.Run("fails when new id conflicts with an existing local brick", func(t *testing.T) {
		a := setup(t)
		_, err := svc.LocalBrickRename(a, "my-local-brick", "another-local-brick", "I want to change the name to another local brick")
		require.ErrorIs(t, err, ErrBrickIDConflict)
	})

	t.Run("successfully renames the local brick", func(t *testing.T) {
		a := setup(t)

		result, err := svc.LocalBrickRename(a, "my-local-brick", "my-renamed-brick", "My Renamed Brick")
		require.NoError(t, err)
		require.Equal(t, "my-renamed-brick", result.ID)

		require.False(t, a.FullPath.Join("bricks", "my-local-brick").Exist())
		require.True(t, a.FullPath.Join("bricks", "my-renamed-brick").Exist())

		configPath := a.FullPath.Join("bricks", "my-renamed-brick", "brick_config.yaml").String()
		raw, err := os.ReadFile(configPath)
		require.NoError(t, err)
		require.Contains(t, string(raw), "my-renamed-brick")
		require.Contains(t, string(raw), "My Renamed Brick")

		appYamlPath := a.FullPath.Join("app.yaml").String()
		appYamlRaw, err := os.ReadFile(appYamlPath)
		require.NoError(t, err)
		require.Contains(t, string(appYamlRaw), "my-renamed-brick")
		require.NotContains(t, string(appYamlRaw), "my-local-brick")
	})

	t.Run("successfully renames a nested local brick", func(t *testing.T) {
		a := setup(t)

		result, err := svc.LocalBrickRename(a, "nested-local-brick", "nested-renamed-brick", "Nested Renamed Brick")
		require.NoError(t, err)
		require.Equal(t, "nested-renamed-brick", result.ID)

		require.False(t, a.FullPath.Join("bricks", "nested", "nested-local-brick").Exist())
		require.True(t, a.FullPath.Join("bricks", "nested", "nested-renamed-brick").Exist())

		configPath := a.FullPath.Join("bricks", "nested", "nested-renamed-brick", "brick_config.yaml").String()
		raw, err := os.ReadFile(configPath)
		require.NoError(t, err)
		require.Contains(t, string(raw), "nested-renamed-brick")
		require.Contains(t, string(raw), "Nested Renamed Brick")

		appYamlPath := a.FullPath.Join("app.yaml").String()
		appYamlRaw, err := os.ReadFile(appYamlPath)
		require.NoError(t, err)
		require.Contains(t, string(appYamlRaw), "nested-renamed-brick")
		require.NotContains(t, string(appYamlRaw), "nested-local-brick")
	})
}

// mustEdit loads the app and takes the token every change of it needs.
func mustEdit(t *testing.T, appPath *paths.Path) app.Editable {
	t.Helper()
	a, err := app.Load(appPath)
	require.NoError(t, err)
	editable, err := a.GetAsEditable()
	require.NoError(t, err)
	return editable
}

func TestAppBrickInstancesLocalSource(t *testing.T) {
	loader, err := bricksindex.NewLoader(platform.GetPlatform(nil), paths.New("testdata"), nil, nil)
	require.NoError(t, err)
	svc := NewService(NoModelLookup, loader)
	a, err := app.Load(paths.New("testdata/dummy-app-with-local-brick"))
	require.NoError(t, err)

	got := f.Map(svc.AppBrickInstancesList(&a).BrickInstances, func(b AppBrickInstanceListItem) bricksindex.Source { return b.Source })
	require.Equal(t, []bricksindex.Source{bricksindex.Local, bricksindex.Local, bricksindex.Local}, got)

	res, err := svc.AppBrickInstanceDetails(t.Context(), &a, "my-local-brick")
	require.NoError(t, err)
	require.Equal(t, bricksindex.Local, res.Source)
}

// modelsOf reads the models of a brick from the models index, as the service locator does.
func modelsOf(idx *modelsindex.ModelsIndex) ModelLookup {
	return ModelLookup{
		CompatibleWithBrick: func(ctx context.Context, brickID string) ([]AIModel, error) {
			matches, err := idx.NewLookup().ByBrick(ctx, brickID)
			return f.Map(matches, func(m modelsindex.AIModelLite) AIModel {
				return AIModel{ID: m.ID, Name: m.Name, Description: m.Description}
			}), err
		},
		ModelForBrick: func(ctx context.Context, modelID, brickID string) (string, bool, error) {
			model, err := idx.NewLookup().ModelForBrick(ctx, modelID, brickID)
			if err != nil || model == nil {
				return "", false, err
			}
			return model.ID, true, nil
		},
	}
}

// writeRemoteIndex saves a remote bricks index with the given bricks in a new folder, for a Loader to read.
func writeRemoteIndex(t *testing.T, bricks []bricksindex.RemoteBrick) *paths.Path {
	t.Helper()
	dir := paths.New(t.TempDir())
	data, err := json.Marshal(map[string][]bricksindex.RemoteBrick{"bricks": bricks})
	require.NoError(t, err)
	require.NoError(t, dir.Join(bricksindex.RemoteIndexFileName).WriteFile(data))
	return dir
}
