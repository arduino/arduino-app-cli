// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package diskusage

import (
	"io/fs"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGet(t *testing.T) {
	stat, err := Get(t.TempDir())
	require.NoError(t, err)
	require.Positive(t, stat.Total)
	require.Positive(t, stat.Free)
	require.LessOrEqual(t, stat.Free, stat.Total)
	require.LessOrEqual(t, stat.Used, stat.Total)

	_, err = Get(filepath.Join(t.TempDir(), "missing"))
	require.Error(t, err)
	if runtime.GOOS != "windows" {
		require.ErrorIs(t, err, fs.ErrNotExist)
	}
}
