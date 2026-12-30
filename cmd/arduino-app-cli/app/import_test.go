// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseFilePathEmpty(t *testing.T) {
	_, _, err := parseFilePath("")
	require.EqualError(t, err, "zip path cannot be empty")
}
