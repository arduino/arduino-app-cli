// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAuthorOrApp(t *testing.T) {
	require.Equal(t, "App", Brick{Source: "App"}.AuthorOrApp())
	require.Equal(t, "Jane", Brick{Source: "App", Author: "Jane"}.AuthorOrApp())
	require.Equal(t, "", Brick{Source: "acme"}.AuthorOrApp())
	require.Equal(t, "Jane", Brick{Source: "acme", Author: "Jane"}.AuthorOrApp())
}
