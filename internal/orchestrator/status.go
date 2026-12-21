// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"regexp"
	"strconv"

	"github.com/moby/moby/api/types/container"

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

// appStatusFromContainers returns the overall status of an app from all of its containers.
func appStatusFromContainers(containers []container.Summary) Status {
	if len(containers) == 0 {
		return StatusUninitialized
	}

	var (
		hasRunning    bool
		hasCreated    bool
		hasStopped    bool
		hasFailed     bool
		hasRemoving   bool
		hasRestarting bool
	)
	for _, c := range containers {
		switch c.State {
		case container.StateRunning:
			hasRunning = true
		case container.StateCreated:
			hasCreated = true
		case container.StatePaused:
			hasStopped = true
		case container.StateExited:
			if exitedContainerFailed(c) {
				hasFailed = true
			} else {
				hasStopped = true
			}
		case container.StateDead:
			hasFailed = true
		case container.StateRemoving:
			hasRemoving = true
		case container.StateRestarting:
			hasRestarting = true
		default:
			hasFailed = true
		}
	}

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
