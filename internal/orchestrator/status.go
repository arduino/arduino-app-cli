// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"regexp"
	"slices"
	"strconv"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/events"

	"github.com/arduino/arduino-app-cli/internal/appbook"
)

type Status = appbook.Status

const (
	StatusStarting      = appbook.StatusStarting
	StatusRunning       = appbook.StatusRunning
	StatusStopping      = appbook.StatusStopping
	StatusStopped       = appbook.StatusStopped
	StatusFailed        = appbook.StatusFailed
	StatusUninitialized = appbook.StatusUninitialized
)

var ParseStatus = appbook.ParseStatus

// appStatusNoAction is used when the status is computed from a plain
// containers snapshot rather than from a Docker event.
const appStatusNoAction events.Action = ""

// appStatusFromContainers computes the app status using the Docker event
// that triggered it, when available. It must be called with the whole list of
// all containers of an app: a subset can produce a different status. A mix of
// running and stopped containers is ambiguous: it can be a start, a stop or a
// failure. The event action disambiguates it without changing the status computed
// from a plain snapshot.
func appStatusFromContainers(containers []container.Summary, action events.Action) Status {
	if len(containers) == 0 {
		return StatusUninitialized
	}

	hasRunning := slices.ContainsFunc(containers, func(s container.Summary) bool { return s.State == container.StateRunning })
	hasCreated := slices.ContainsFunc(containers, func(s container.Summary) bool { return s.State == container.StateCreated })
	hasRemoving := slices.ContainsFunc(containers, func(s container.Summary) bool { return s.State == container.StateRemoving })
	hasRestarting := slices.ContainsFunc(containers, func(s container.Summary) bool { return s.State == container.StateRestarting })
	hasStopped := slices.ContainsFunc(containers, func(s container.Summary) bool {
		return s.State == container.StatePaused || (s.State == container.StateExited && !exitedContainerFailed(s))
	})
	hasFailed := slices.ContainsFunc(containers, func(s container.Summary) bool {
		return s.State == container.StateDead || (s.State == container.StateExited && exitedContainerFailed(s))
	})

	switch {
	case hasFailed:
		return StatusFailed
	case hasRemoving:
		return StatusStopping
	case hasRestarting:
		return StatusStarting
	case hasRunning && hasCreated:
		return StatusStarting
	case hasRunning && !hasStopped:
		return StatusRunning
	case hasRunning:
		switch action {
		case events.ActionStart, events.ActionRestart:
			return StatusStarting
		case events.ActionStop, events.ActionDie, events.ActionKill:
			return StatusStopping
		}
		return StatusFailed
	default:
		return StatusStopped
	}
}

func exitedContainerFailed(c container.Summary) bool {
	exitCode, ok := parseExitCode(c.Status)
	if !ok {
		return true
	}
	isMain, _ := strconv.ParseBool(c.Labels[DockerAppMainLabel])
	// POSIX exit code greater than 128+n means terminated by signal https://tldp.org/LDP/abs/html/exitcodes.html
	if exitCode > 128 {
		return false
	}
	// Non-main services exiting with 0 are also considered stopped. Main exiting with 0 is considered failed.
	return isMain || exitCode != 0
}

var exitCodeRegex = regexp.MustCompile(`Exited \((\d+)\)`)

func parseExitCode(statusMessage string) (int, bool) {
	matches := exitCodeRegex.FindStringSubmatch(statusMessage)
	if len(matches) < 2 {
		// not matching an exit code
		return 0, false
	}
	exitCode, err := strconv.Atoi(matches[1])
	if err != nil {
		return 0, false
	}
	return exitCode, true
}
