// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"fmt"
	"strings"
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

func TestComposeTemplateMountsThirdPartyBricks(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	bricksDir := cfg.BricksDir()
	brickDir := bricksDir.Join("acme", "camera", "1.0.0", "src", "acme", "camera")
	require.NoError(t, brickDir.MkdirAll())
	require.NoError(t, brickDir.Join("brick_config.yaml").WriteFile([]byte("id: acme:camera\nname: Camera\n")))

	testApp := app.ArduinoApp{
		Name:       "TestApp",
		Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "arduino:web_ui"}, {ID: "acme:camera", Version: "1.0.0"}}},
		FullPath:   paths.New(t.TempDir()),
	}
	require.NoError(t, testApp.ProvisioningStateDir().MkdirAll())
	loader, err := bricksindex.NewLoader(platform.Platform{}, paths.New(t.TempDir()), bricksDir, nil)
	require.NoError(t, err)
	bricksIndex := loader.Load()
	bricksIndex.BuiltInBricks = []bricksindex.Brick{{ID: "arduino:web_ui"}}

	require.NoError(t, generateComposeTemplate(&testApp, testApp.ProvisioningStateDir(), bricksIndex, &servicesindex.ServicesIndex{}, "python-apps-base", cfg, types.Mapping{}, platform.Platform{}, true))

	data, err := testApp.AppComposeTemplateFilePath().ReadFile()
	require.NoError(t, err)
	var compose struct {
		Services struct {
			Main struct {
				Volumes []any `yaml:"volumes"`
			} `yaml:"main"`
		} `yaml:"services"`
	}
	require.NoError(t, yaml.Unmarshal(data, &compose))
	var brickMounts []any
	for _, v := range compose.Services.Main.Volumes {
		if m, ok := v.(map[string]any); ok && strings.HasPrefix(fmt.Sprint(m["target"]), thirdPartyBricksDir) {
			brickMounts = append(brickMounts, m)
		}
	}
	// Only the third-party brick is mounted, read/write, at a folder named after a hash of acme/camera.
	// The source is answered on the board the app runs on, as a release does not ship the brick.
	require.Equal(t, []any{map[string]any{
		"type":   "bind",
		"source": "${THIRD_PARTY_BRICKS_PATH}/acme/camera/1.0.0/src/acme/camera",
		"target": "/opt/third-party-bricks/acme/camera",
		"bind":   map[string]any{"create_host_path": false},
	}}, brickMounts)

	// The render answers the source with the folder the bricks are installed in on this board.
	env := hostEnvironment(t.Context(), testApp.FullPath, cfg)
	prj, err := renderComposeFile(t.Context(), &testApp, env, types.Mapping{}, "test-app")
	require.NoError(t, err)
	main, err := prj.GetService("main")
	require.NoError(t, err)
	var sources []string
	for _, v := range main.Volumes {
		if strings.HasPrefix(v.Target, thirdPartyBricksDir) {
			sources = append(sources, v.Source)
		}
	}
	require.Equal(t, []string{brickDir.String()}, sources)
}

func TestFrozenLookup(t *testing.T) {
	// The registry is read when the configuration is built, so what the environment says
	// afterwards is what a start would see: the frozen file must keep the build's answer.
	t.Setenv("DOCKER_REGISTRY_BASE", "build.example/")
	cfg := setTestOrchestratorConfig(t)
	t.Setenv("DOCKER_REGISTRY_BASE", "start.example/")
	t.Setenv("LOG_LEVEL", "debug")

	lookup := frozenLookup(cfg, types.Mapping{
		// Compose syntax, as appEnvironment writes it.
		"MODEL_PROMPT": "cost is 5$$ a day",
		// A secret is in appEnv as a reference to itself.
		"API_KEY": "${API_KEY}",
	})

	tests := []struct {
		name     string
		variable string
		want     string
		wantSet  bool
	}{
		{
			name:     "an app value goes in as it is",
			variable: "MODEL_PROMPT",
			want:     "cost is 5$$ a day",
			wantSet:  true,
		},
		{
			name:     "a secret stays a reference",
			variable: "API_KEY",
			want:     "${API_KEY}",
			wantSet:  true,
		},
		{
			name:     "the registry is the one the build resolved",
			variable: "DOCKER_REGISTRY_BASE",
			want:     "build.example/",
			wantSet:  true,
		},
		{
			name:     "a variable no brick declares comes from the environment",
			variable: "LOG_LEVEL",
			want:     "debug",
			wantSet:  true,
		},
		{
			name:     "a variable no one declares is not answered",
			variable: "NOT_DECLARED_ANYWHERE",
			want:     "",
			wantSet:  false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value, set := lookup(test.variable)
			assert.Equal(t, test.wantSet, set)
			assert.Equal(t, test.want, value)
		})
	}

	t.Run("a host fact stays as written, default included", func(t *testing.T) {
		frozen, err := frozenYAML([]byte("volumes:\n  - ${HOST_DSP_INSTALLATION_PATH:-/usr/share/qcom}:/usr/share/qcom\n"), lookup)
		require.NoError(t, err)
		assert.Contains(t, string(frozen), "${HOST_DSP_INSTALLATION_PATH:-/usr/share/qcom}:/usr/share/qcom")
	})

	// The frozen copy is compose text again: each case is what the render step must read.
	frozenCases := []struct {
		name  string
		value string
		want  string
	}{
		{"a literal $$ stays escaped", `sh -c "pid=$$(pgrep -o hypercorn) && kill -TERM $$pid || true"`, `pid=$$(pgrep -o hypercorn) && kill -TERM $$pid || true`},
		{"a $$ in a default stays escaped", `${NOT_DECLARED_ANYWHERE:-a$$b}`, `a$$b`},
		{"a $$ after a default in the same value stays escaped", `${NOT_DECLARED_ANYWHERE:-a} $$pid ${LOG_LEVEL}`, `a $$pid debug`},
	}
	for _, test := range frozenCases {
		t.Run(test.name, func(t *testing.T) {
			frozen, err := frozenYAML([]byte("command: '"+test.value+"'\n"), lookup)
			require.NoError(t, err)
			assert.Contains(t, string(frozen), test.want)
		})
	}
}

func TestFrozenComposeIncludes(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	compose := []byte("services:\n  svc:\n    image: busybox\n")

	assetCompose := cfg.AssetDir().Join("compose", "arduino", "asset_brick", "brick_compose.yaml")
	require.NoError(t, assetCompose.Parent().MkdirAll())
	require.NoError(t, assetCompose.WriteFile(compose))

	thirdPartyCompose := cfg.BricksDir().Join("acme", "camera", "1.0.0", "src", "acme", "camera", "brick_compose.yaml")
	require.NoError(t, thirdPartyCompose.Parent().MkdirAll())
	require.NoError(t, thirdPartyCompose.WriteFile(compose))

	// A brick the app brings along is outside the asset dir, at a different depth.
	appDir := paths.New(t.TempDir()).Join("home", "arduino", "ArduinoApps", "my-app")
	localCompose := appDir.Join("bricks", "local_brick", "brick_compose.yaml")
	// Nested bricks with the same folder name must not share a copy.
	nestedComposeA := appDir.Join("bricks", "a", "nested_brick", "brick_compose.yaml")
	nestedComposeB := appDir.Join("bricks", "b", "nested_brick", "brick_compose.yaml")
	for _, c := range []*paths.Path{localCompose, nestedComposeA, nestedComposeB} {
		require.NoError(t, c.Parent().MkdirAll())
		require.NoError(t, c.WriteFile(compose))
	}

	genPath := appDir.Join(".cache")
	require.NoError(t, genPath.MkdirAll())

	includes, err := frozenComposeIncludes(
		paths.NewPathList(assetCompose.String(), thirdPartyCompose.String(), localCompose.String(), nestedComposeA.String(), nestedComposeB.String()),
		appDir, genPath, cfg, types.Mapping{},
	)
	require.NoError(t, err)
	assert.Equal(t, []composeInclude{
		{Path: "compose/compose/arduino/asset_brick/brick_compose.yaml"},
		// An installed brick is copied apart from the app, and its relative paths stay in its folder.
		{Path: "compose/third-party-bricks/acme/camera/1.0.0/src/acme/camera/brick_compose.yaml", ProjectDirectory: "${THIRD_PARTY_BRICKS_PATH}/acme/camera/1.0.0/src/acme/camera"},
		{Path: "compose/bricks/local_brick/brick_compose.yaml", ProjectDirectory: "${APP_HOME}/bricks/local_brick"},
		{Path: "compose/bricks/a/nested_brick/brick_compose.yaml", ProjectDirectory: "${APP_HOME}/bricks/a/nested_brick"},
		{Path: "compose/bricks/b/nested_brick/brick_compose.yaml", ProjectDirectory: "${APP_HOME}/bricks/b/nested_brick"},
	}, includes)
	for _, include := range includes {
		assert.FileExists(t, genPath.Join(include.Path).String())
	}

	// A release generates in its prebuild dir, installed as the .cache of the app.
	prebuildDir := paths.New(t.TempDir()).Join("my-app-release", "prebuild")
	require.NoError(t, prebuildDir.MkdirAll())
	includes, err = frozenComposeIncludes(paths.NewPathList(localCompose.String()), appDir, prebuildDir, cfg, types.Mapping{})
	require.NoError(t, err)
	assert.Equal(t, []composeInclude{
		{Path: "compose/bricks/local_brick/brick_compose.yaml", ProjectDirectory: "${APP_HOME}/bricks/local_brick"},
	}, includes)
}
