// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
)

func TestAuthorOf(t *testing.T) {
	require.Equal(t, "App", authorOf(bricksindex.Brick{Source: "App"}))
	require.Equal(t, "Jane", authorOf(bricksindex.Brick{Source: "App", Author: "Jane"}))
	require.Equal(t, "", authorOf(bricksindex.Brick{Source: "acme"}))
	require.Equal(t, "Jane", authorOf(bricksindex.Brick{Source: "acme", Author: "Jane"}))
}
