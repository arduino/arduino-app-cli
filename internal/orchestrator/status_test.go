// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"
	"github.com/stretchr/testify/assert"
)

func appContainerSummary(state container.ContainerState, isMain bool, status string) container.Summary {
	labels := map[string]string{DockerAppPathLabel: "path1"}
	if isMain {
		labels[DockerAppMainLabel] = "true"
	}
	return container.Summary{
		Labels: labels,
		State:  state,
		Status: status,
	}
}

func TestAppStatusFromContainersWithAction(t *testing.T) {
	runningMain := appContainerSummary(container.StateRunning, true, "Up 5 minutes")
	runningDependency := appContainerSummary(container.StateRunning, false, "Up 5 minutes")
	createdMain := appContainerSummary(container.StateCreated, true, "Created")
	createdDependency := appContainerSummary(container.StateCreated, false, "Created")
	pausedDependency := appContainerSummary(container.StatePaused, false, "Up 5 minutes (Paused)")
	exitedBenignDependency := appContainerSummary(container.StateExited, false, "Exited (0) 1 minute ago")
	exitedSignalMain := appContainerSummary(container.StateExited, true, "Exited (137) 1 minute ago")
	exitedFailedDependency := appContainerSummary(container.StateExited, false, "Exited (1) 1 minute ago")
	exitedZeroMain := appContainerSummary(container.StateExited, true, "Exited (0) 1 minute ago")
	deadDependency := appContainerSummary(container.StateDead, false, "Dead")
	removingDependency := appContainerSummary(container.StateRemoving, false, "Removing")
	restartingDependency := appContainerSummary(container.StateRestarting, false, "Restarting")

	tests := []struct {
		name       string
		containers []container.Summary
		action     events.Action
		want       Status
	}{
		{
			name: "no containers",
			want: StatusUninitialized,
		},
		{
			name:       "all running",
			containers: []container.Summary{runningMain, runningDependency},
			want:       StatusRunning,
		},
		{
			name:       "all created",
			containers: []container.Summary{createdMain, createdDependency},
			want:       StatusStopped,
		},
		{
			name:       "all paused",
			containers: []container.Summary{pausedDependency},
			want:       StatusStopped,
		},
		{
			name:       "all exited benignly",
			containers: []container.Summary{exitedSignalMain, exitedBenignDependency},
			want:       StatusStopped,
		},
		{
			name:       "all stopped states",
			containers: []container.Summary{createdMain, pausedDependency, exitedBenignDependency},
			want:       StatusStopped,
		},
		{
			name:       "running and created is starting",
			containers: []container.Summary{createdMain, runningDependency},
			want:       StatusStarting,
		},
		{
			name:       "running and created stays starting with a stop action",
			containers: []container.Summary{createdMain, runningDependency},
			action:     events.ActionStop,
			want:       StatusStarting,
		},
		{
			name:       "running and restarting is starting",
			containers: []container.Summary{runningMain, restartingDependency},
			want:       StatusStarting,
		},
		{
			name:       "running and removing is stopping",
			containers: []container.Summary{runningMain, removingDependency},
			want:       StatusStopping,
		},
		{
			name:       "removing takes precedence over restarting",
			containers: []container.Summary{restartingDependency, removingDependency},
			want:       StatusStopping,
		},
		{
			name:       "dead container is failed",
			containers: []container.Summary{runningMain, deadDependency},
			want:       StatusFailed,
		},
		{
			name:       "failed takes precedence over removing, restarting and the event action",
			containers: []container.Summary{runningMain, deadDependency, removingDependency, restartingDependency},
			action:     events.ActionStart,
			want:       StatusFailed,
		},
		{
			name:       "failed exited container takes precedence over the event action",
			containers: []container.Summary{runningMain, exitedFailedDependency},
			action:     events.ActionStop,
			want:       StatusFailed,
		},
		{
			name:       "restarting and benign exited is starting",
			containers: []container.Summary{restartingDependency, exitedSignalMain},
			want:       StatusStarting,
		},
		{
			name:       "restarting and failed exited is failed",
			containers: []container.Summary{restartingDependency, exitedFailedDependency},
			want:       StatusFailed,
		},
		{
			name:       "main exit 0 is failed",
			containers: []container.Summary{exitedZeroMain, exitedBenignDependency},
			want:       StatusFailed,
		},
		{
			name:       "exited without an exit code is failed",
			containers: []container.Summary{appContainerSummary(container.StateExited, false, "Exited")},
			want:       StatusFailed,
		},
		{
			name:       "running and benign exited without action is failed",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			want:       StatusFailed,
		},
		{
			name:       "running and benign exited with create action is failed",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			action:     events.ActionCreate,
			want:       StatusFailed,
		},
		{
			name:       "running and benign exited with start action is starting",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			action:     events.ActionStart,
			want:       StatusStarting,
		},
		{
			name:       "running and benign exited with restart action is starting",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			action:     events.ActionRestart,
			want:       StatusStarting,
		},
		{
			name:       "running and benign exited with stop action is stopping",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			action:     events.ActionStop,
			want:       StatusStopping,
		},
		{
			name:       "running and benign exited with die action is stopping",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			action:     events.ActionDie,
			want:       StatusStopping,
		},
		{
			name:       "running and benign exited with kill action is stopping",
			containers: []container.Summary{runningMain, exitedBenignDependency},
			action:     events.ActionKill,
			want:       StatusStopping,
		},
		{
			name:       "running and paused without action is failed",
			containers: []container.Summary{runningMain, pausedDependency},
			want:       StatusFailed,
		},
		{
			name:       "running and paused with start action is starting",
			containers: []container.Summary{runningMain, pausedDependency},
			action:     events.ActionStart,
			want:       StatusStarting,
		},
		{
			name:       "running and paused with stop action is stopping",
			containers: []container.Summary{runningMain, pausedDependency},
			action:     events.ActionStop,
			want:       StatusStopping,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, appStatusFromContainersWithAction(tt.containers, tt.action))
		})
	}
}
