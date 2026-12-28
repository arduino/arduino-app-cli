// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"errors"

	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/render"
)

// appErrorCode converts an error from an app install, prepare, start or restart, to
// an error code used in the SSE streams.
func appErrorCode(err error) render.SSEErrCode {
	// The order here matters because a joined error can match more than one case.
	switch {
	case errors.Is(err, orchestrator.ErrNotPrepared):
		return render.NotPreparedErr
	case errors.Is(err, orchestrator.ErrAppAlreadyExists):
		return render.AppAlreadyExistsErr
	case errors.Is(err, orchestrator.ErrAnotherAppRunning):
		return render.AnotherAppRunningErr
	case errors.Is(err, orchestrator.ErrResourceDownload):
		if orchestrator.IsNoDiskSpace(err) {
			return render.AdditionalResourceDownloadNoSpaceErr
		}
		return render.AdditionalResourceDownloadErr
	case errors.Is(err, orchestrator.ErrExtraction):
		return render.ExtractionErr
	case errors.Is(err, orchestrator.ErrArchiveRejected):
		return render.AppArchiveRejectedErr
	case errors.Is(err, orchestrator.ErrAppYamlInvalid):
		return render.AppYamlInvalidErr
	case errors.Is(err, orchestrator.ErrAppNotCompatible):
		return render.AppNotCompatibleErr
	case errors.Is(err, orchestrator.ErrBadRequest):
		return render.BadRequestErr
	case orchestrator.IsNoDiskSpace(err):
		return render.NoDiskSpaceErr
	default:
		return render.InternalServiceErr
	}
}
