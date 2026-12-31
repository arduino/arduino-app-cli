// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
)

func TestCheckForModelReferences(t *testing.T) {
	const modelID = "test-model"
	type appSpec struct {
		name    string
		example bool
		model   string
	}
	tests := []struct {
		name string
		apps []appSpec
		want []string
	}{
		{
			name: "model referenced only by an example",
			apps: []appSpec{{name: "example-using-model", example: true, model: modelID}},
			want: []string{},
		},
		{
			name: "model referenced by a user app",
			apps: []appSpec{{name: "app-using-model", model: modelID}},
			want: []string{"app-using-model"},
		},
		{
			name: "model referenced by both an example and a user app",
			apps: []appSpec{
				{name: "example-using-model", example: true, model: modelID},
				{name: "app-using-model", model: modelID},
			},
			want: []string{"app-using-model"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := setTestOrchestratorConfig(t)
			idProvider := appid.NewAppProvider(cfg, unoQPlatform)
			dockerCli := newFakeDockerCli(t, nil)

			for _, spec := range tt.apps {
				id := createApp(t, spec.name, spec.example, idProvider, cfg)
				loaded, err := app.Load(id.ToPath())
				require.NoError(t, err)
				loaded.Descriptor.Bricks = []app.Brick{{ID: "arduino:audio_classification", Model: spec.model}}
				require.NoError(t, mustEdit(t, &loaded).Save())
			}

			references, runningApp, err := checkForModelReferences(t.Context(), dockerCli, cfg, idProvider, &bricksindex.BricksIndex{}, modelID, unoQPlatform)
			require.NoError(t, err)
			require.ElementsMatch(t, tt.want, references)
			require.Nil(t, runningApp)
		})
	}
}
