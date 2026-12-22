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

func StatusFromDockerState(s container.ContainerState, statusMessage string, isMain bool) Status {
	switch s {
	case container.StateRunning:
		return StatusRunning
	case container.StateRestarting:
		return StatusStarting
	case container.StateRemoving:
		return StatusStopping
	case container.StateCreated, container.StatePaused:
		return StatusStopped
	case container.StateExited:
		exitCode, ok := parseExitCode(statusMessage)
		if !ok {
			return StatusFailed
		}
		// POSIX exit code greater than 128+n means terminated by signal https://tldp.org/LDP/abs/html/exitcodes.html
		// Non-main services exiting with 0 are also considered stopped. Main exiting with 0 is considered failed.
		if exitCode > 128 || (!isMain && exitCode == 0) {
			return StatusStopped
		}
		return StatusFailed
	case container.StateDead:
		return StatusFailed
	default:
		panic("unreachable")
	}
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
