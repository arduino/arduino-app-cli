// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"testing"

	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
)

func TestMergeVersions(t *testing.T) {
	v := semver.MustParse
	releases := []*bricksindex.RemoteRelease{ // from the oldest, as SupportedReleases
		{Version: v("1.0.0"), Size: 100},
		{Version: v("1.2.0"), Size: 120},
	}

	t.Run("not installed lists the releases from the newest", func(t *testing.T) {
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Size: 120},
			{Version: "1.0.0", Size: 100},
		}, mergeVersions(nil, releases))
	})

	t.Run("installed versions are marked, also the ones not released", func(t *testing.T) {
		installed := []*semver.Version{v("1.0.0"), v("0.9.0")}
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Size: 120},
			{Version: "1.0.0", Installed: true, Size: 100},
			{Version: "0.9.0", Installed: true},
		}, mergeVersions(installed, releases))
	})

	t.Run("equal versions are merged, keeping the one of the index", func(t *testing.T) {
		installed := []*semver.Version{v("1.2")}
		require.Equal(t, []BrickVersion{
			{Version: "1.2.0", Installed: true, Size: 120},
			{Version: "1.0.0", Size: 100},
		}, mergeVersions(installed, releases))
	})

	t.Run("an installed version newer than the releases comes first", func(t *testing.T) {
		installed := []*semver.Version{v("2.0.0"), v("1.0.0")}
		require.Equal(t, []BrickVersion{
			{Version: "2.0.0", Installed: true},
			{Version: "1.2.0", Size: 120},
			{Version: "1.0.0", Installed: true, Size: 100},
		}, mergeVersions(installed, releases))
	})

	t.Run("a brick not in the index has only its installed versions", func(t *testing.T) {
		installed := []*semver.Version{v("1.0.0")}
		require.Equal(t, []BrickVersion{
			{Version: "1.0.0", Installed: true},
		}, mergeVersions(installed, nil))
	})
}
