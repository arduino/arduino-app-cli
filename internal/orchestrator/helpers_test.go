// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAppStatus(t *testing.T) {
	tests := []struct {
		name           string
		containerState []container.ContainerState
		statusMessage  []string
		isMain         []bool
		want           Status
	}{
		{
			name:           "everything running",
			containerState: []container.ContainerState{container.StateRunning, container.StateRunning},
			statusMessage:  []string{"Up 5 minutes", "Up 10 minutes"},
			isMain:         []bool{true, false},
			want:           StatusRunning,
		},
		{
			name:           "everything stopped",
			containerState: []container.ContainerState{container.StateCreated, container.StatePaused, container.StateExited},
			statusMessage:  []string{"Created", "Paused", "Exited (137)"},
			isMain:         []bool{true, false, false},
			want:           StatusStopped,
		},
		{
			name:           "one container running and one only created",
			containerState: []container.ContainerState{container.StateCreated, container.StateRunning},
			statusMessage:  []string{"Created", "Up 5 minutes"},
			isMain:         []bool{true, false},
			want:           StatusStarting,
		},
		{
			name:           "failed container",
			containerState: []container.ContainerState{container.StateRunning, container.StateDead},
			statusMessage:  []string{"Up 5 minutes", "Dead"},
			isMain:         []bool{true, false},
			want:           StatusFailed,
		},
		{
			name:           "failed container takes precedence over stopping and starting",
			containerState: []container.ContainerState{container.StateRunning, container.StateDead, container.StateRemoving, container.StateRestarting},
			statusMessage:  []string{"Up 5 minutes", "Dead", "Removing", "Restarting"},
			isMain:         []bool{true, false, false, false},
			want:           StatusFailed,
		},
		{
			name:           "stopping",
			containerState: []container.ContainerState{container.StateRunning, container.StateRemoving},
			statusMessage:  []string{"Up 5 minutes", "Removing"},
			isMain:         []bool{true, false},
			want:           StatusStopping,
		},
		{
			name:           "stopping takes precedence over starting",
			containerState: []container.ContainerState{container.StateRunning, container.StateRestarting, container.StateRemoving},
			statusMessage:  []string{"Up 5 minutes", "Restarting", "Removing"},
			isMain:         []bool{true, false, false},
			want:           StatusStopping,
		},
		{
			name:           "starting",
			containerState: []container.ContainerState{container.StateRestarting, container.StateExited},
			statusMessage:  []string{"Restarting", "Exited (129)"},
			isMain:         []bool{true, false},
			want:           StatusStarting,
		},
		{
			name:           "failed",
			containerState: []container.ContainerState{container.StateRestarting, container.StateExited},
			statusMessage:  []string{"Restarting", "Exited (1)"},
			isMain:         []bool{true, false},
			want:           StatusFailed,
		},
		{
			name:           "non-main exit 0 is considered stopped",
			containerState: []container.ContainerState{container.StateExited, container.StateExited},
			statusMessage:  []string{"Exited (137)", "Exited (0)"},
			isMain:         []bool{true, false},
			want:           StatusStopped,
		},
		{
			name:           "main exit 0 is considered failed",
			containerState: []container.ContainerState{container.StateExited, container.StateExited},
			statusMessage:  []string{"Exited (0)", "Exited (0)"},
			isMain:         []bool{true, false},
			want:           StatusFailed,
		},
		{
			name:           "non-main exit 143 (> 128) is considered stopped",
			containerState: []container.ContainerState{container.StateExited, container.StateExited},
			statusMessage:  []string{"Exited (137)", "Exited (143)"},
			isMain:         []bool{true, false},
			want:           StatusStopped,
		},
		{
			name:           "non-main exit 1 is considered failed",
			containerState: []container.ContainerState{container.StateExited, container.StateExited},
			statusMessage:  []string{"Exited (137)", "Exited (1)"},
			isMain:         []bool{true, false},
			want:           StatusFailed,
		},
		{
			name:           "unlabeled container with exit 0 is considered stopped",
			containerState: []container.ContainerState{container.StateExited},
			statusMessage:  []string{"Exited (0)"},
			isMain:         []bool{false},
			want:           StatusStopped,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var input []container.Summary
			for i, c := range tc.containerState {
				labels := map[string]string{DockerAppPathLabel: "path1"}
				if len(tc.isMain) > i && tc.isMain[i] {
					labels[DockerAppMainLabel] = "true"
				}
				input = append(input, container.Summary{
					Labels: labels,
					State:  c,
					Status: tc.statusMessage[i],
				})
			}
			res := parseAppStatuses(input)
			require.Len(t, res, 1)
			require.Equal(t, tc.want, res[0].Status)
			require.Equal(t, "path1", res[0].AppPath.String())
		})
	}
}

func TestAppStatusFromContainers(t *testing.T) {
	assert.Equal(t, StatusUninitialized, appStatusFromContainers(nil, appStatusNoAction))
}

func Test_parseAppStatus(t *testing.T) {
	tests := []struct {
		name       string
		containers []container.Summary
		want       []AppStatusInfo
	}{
		{
			name: "one container exit with code 137",
			containers: []container.Summary{
				{
					ID: "id1",
					Labels: map[string]string{
						DockerAppLabel:         "true",
						DockerAppLauncherLabel: "true",
						DockerAppMainLabel:     "true",
						DockerAppPathLabel:     "/home/arduino/ArduinoApps/myapp",
					},
					State:  container.StateRunning,
					Status: "running",
				},
				{
					ID: "id2",
					Labels: map[string]string{
						DockerAppLabel:         "true",
						DockerAppLauncherLabel: "true",
						DockerAppPathLabel:     "/home/arduino/ArduinoApps/myapp",
					},
					State:  container.StateExited,
					Status: "Exited (137) 24 minutes ago",
				},
			},
			want: []AppStatusInfo{
				{
					AppPath: paths.New("/home/arduino/ArduinoApps/myapp"),
					Status:  "failed",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseAppStatuses(tt.containers)
			assert.Equal(t, tt.want, got)
		})
	}
}
