// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package release

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testManifest = "schema: 1\nname: my-app\ntarget: unoq\ncreated_at: 2026-09-14T13:45:12Z\n"

func TestReadReleaseSecrets(t *testing.T) {
	appYaml := `name: my-app
bricks:
  - arduino:cloud
  - arduino:weather:
      version: 1.2.0
      variables:
        CITY: Turin
  - my:local
  - arduino:not-declared
`
	bricksList := `bricks:
  - id: arduino:cloud
    name: Cloud
    variables:
      - name: DEVICE_ID
        description: The device ID
        secret: true
      - name: SERVER
        default_value: iot.arduino.cc
  - id: arduino:unused
    variables:
      - name: UNUSED_TOKEN
        secret: true
`
	frozenConfig := `bricks:
  - id: arduino:weather
    version: 1.2.0
    variables:
      - name: API_KEY
        description: The weather API key
        secret: true
      - name: CITY
`
	localBrick := `id: my:local
variables:
  - name: LOCAL_TOKEN
    secret: true
`
	archivePath := writeTestArchive(t, map[string]string{
		"release.yaml":                          testManifest,
		"prebuild/bricks-list.yaml":             bricksList,
		"prebuild/frozen-bricks-config.yaml":    frozenConfig,
		"src/bricks/local/brick_config.yaml":    localBrick,
		"src/app.yaml":                          appYaml,
		"src/bricks/local/README.md":            "variables:\n  - name: NOT_A_CONFIG\n    secret: true\n",
		"prebuild/sketch/brick_config.yaml":     "id: my:local\n",
		"src/bricks/nested/x/brick_config.yaml": "id: my:other\nvariables:\n  - name: OTHER\n    secret: true\n",
	}, []string{
		"release.yaml",
		"prebuild/bricks-list.yaml",
		"src/bricks/local/brick_config.yaml",
		"src/bricks/local/README.md",
		"prebuild/sketch/brick_config.yaml",
		"src/bricks/nested/x/brick_config.yaml",
		"src/app.yaml",
		"prebuild/frozen-bricks-config.yaml",
	})

	secrets, err := ReadReleaseSecrets(archivePath)
	require.NoError(t, err)
	// In the order of app.yaml; only the bricks the app uses; a brick with no definition is skipped.
	assert.Equal(t, []ReleaseSecret{
		{BrickID: "arduino:cloud", Name: "DEVICE_ID", Description: "The device ID"},
		{BrickID: "arduino:weather", Name: "API_KEY", Description: "The weather API key"},
		{BrickID: "my:local", Name: "LOCAL_TOKEN"},
	}, secrets)
}

func TestReadReleaseSecretsNoSecrets(t *testing.T) {
	archivePath := writeTestArchive(t, map[string]string{
		"release.yaml": testManifest,
		"src/app.yaml": "name: my-app\n",
	}, []string{"release.yaml", "src/app.yaml"})

	secrets, err := ReadReleaseSecrets(archivePath)
	require.NoError(t, err)
	assert.Empty(t, secrets)
	assert.NotNil(t, secrets)
}

func TestReadReleaseSecretsNoApp(t *testing.T) {
	archivePath := writeTestArchive(t, map[string]string{
		"release.yaml": testManifest,
	}, []string{"release.yaml"})

	_, err := ReadReleaseSecrets(archivePath)
	assert.ErrorContains(t, err, "carries no src/app.yaml")
}

func TestReadReleaseSecretsNoManifest(t *testing.T) {
	archivePath := writeTestArchive(t, map[string]string{
		"src/app.yaml": "name: my-app\n",
	}, []string{"src/app.yaml"})

	_, err := ReadReleaseSecrets(archivePath)
	assert.ErrorContains(t, err, "no release manifest")
}

func TestReadReleaseSecretsInvalidBrickItem(t *testing.T) {
	archivePath := writeTestArchive(t, map[string]string{
		"release.yaml": testManifest,
		"src/app.yaml": "name: my-app\nbricks:\n  - a: {}\n    b: {}\n",
	}, []string{"release.yaml", "src/app.yaml"})

	_, err := ReadReleaseSecrets(archivePath)
	assert.ErrorContains(t, err, "cannot read src/app.yaml: invalid brick item")
}
