// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"errors"
	"strings"
	"syscall"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
)

var (
	ErrArchiveRejected   = errors.New("the release archive is rejected")
	ErrAppYamlInvalid    = errors.New("the manifest or app.yaml is invalid")
	ErrAppNotCompatible  = errors.New("the app is not compatible with the board")
	ErrExtraction        = errors.New("the release archive cannot be extracted")
	ErrResourceDownload  = errors.New("an additional resource cannot be downloaded")
	ErrAnotherAppRunning = errors.New("another app is running")
)

// kindError tags an existing error with a kind, so that code receiving these errors can categorize the
// cause and return specific SSE stream errors codes, for each kind of internal error.
type kindError struct{ err, kind error }

func (e kindError) Error() string   { return e.err.Error() }
func (e kindError) Unwrap() []error { return []error{e.err, e.kind} }

func withKind(kind, err error) error {
	if err == nil {
		return nil
	}
	return kindError{err: err, kind: kind}
}

// IsNoDiskSpace reports whether err comes from a full disk.
func IsNoDiskSpace(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, syscall.ENOSPC) ||
		errors.Is(err, dockerhelper.ErrOutOfSpace) ||
		errors.Is(err, bricksindex.ErrInsufficientStorage) ||
		errors.Is(err, modelsindex.ErrInsufficientStorage) ||
		// The docker engine reports its own full disk as text only.
		strings.Contains(err.Error(), "no space left on device")
}
