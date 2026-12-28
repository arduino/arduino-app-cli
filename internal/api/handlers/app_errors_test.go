// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/render"
)

func TestAppErrorCode(t *testing.T) {
	join := func(errs ...error) error { return fmt.Errorf("failed: %w", errors.Join(errs...)) }
	tests := []struct {
		name string
		err  error
		want render.SSEErrCode
	}{
		{"not prepared wins over the others", join(orchestrator.ErrAppNotCompatible, orchestrator.ErrNotPrepared), render.NotPreparedErr},
		{"download", join(orchestrator.ErrResourceDownload), render.AdditionalResourceDownloadErr},
		{"download on a full disk", join(orchestrator.ErrResourceDownload, dockerhelper.ErrOutOfSpace), render.AdditionalResourceDownloadNoSpaceErr},
		{"extraction on a full disk", join(orchestrator.ErrExtraction, syscall.ENOSPC), render.ExtractionErr},
		{"rejected archive", join(orchestrator.ErrBadRequest, orchestrator.ErrArchiveRejected), render.AppArchiveRejectedErr},
		{"full disk", join(dockerhelper.ErrOutOfSpace), render.NoDiskSpaceErr},
		{"full disk of the engine", errors.New("write /var/lib/docker: no space left on device"), render.NoDiskSpaceErr},
		{"anything else", errors.New("boom"), render.InternalServiceErr},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, appErrorCode(tc.err))
		})
	}
}
