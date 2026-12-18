// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package pipewire

import (
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func TestReadLingerRecord(t *testing.T) {
	tmp := paths.New(t.TempDir())
	t.Setenv("ARDUINO_APP_CLI__APPS_DIR", tmp.Join("apps").String())
	t.Setenv("ARDUINO_APP_CLI__DATA_DIR", tmp.Join("data").String())
	cfg, err := config.NewFromEnv()
	require.NoError(t, err)

	t.Run("no record", func(t *testing.T) {
		owned, mtime, err := readLingerRecord(cfg)
		require.NoError(t, err)
		assert.False(t, owned)
		assert.True(t, mtime.IsZero())
	})

	t.Run("saved record keeps nanoseconds", func(t *testing.T) {
		saved := time.Date(2026, 12, 18, 16, 36, 48, 123456789, time.FixedZone("CET", 3600))
		require.NoError(t, saveLingerRecord(cfg, saved))

		owned, mtime, err := readLingerRecord(cfg)
		require.NoError(t, err)
		assert.True(t, owned)
		assert.True(t, mtime.Equal(saved), "got %s, want %s", mtime, saved)
	})

	t.Run("corrupted record", func(t *testing.T) {
		require.NoError(t, lingerRecordPath(cfg).WriteFile([]byte("not a time")))

		owned, mtime, err := readLingerRecord(cfg)
		require.ErrorContains(t, err, "parse recorded linger mtime")
		assert.False(t, owned)
		assert.True(t, mtime.IsZero())
	})

	t.Run("cleared record", func(t *testing.T) {
		require.NoError(t, clearLingerRecord(cfg))

		owned, _, err := readLingerRecord(cfg)
		require.NoError(t, err)
		assert.False(t, owned)
	})
}
