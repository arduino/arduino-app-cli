// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"testing"

	rpc "github.com/arduino/arduino-cli/rpc/cc/arduino/cli/commands/v1"
	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"
)

func TestSketchFingerprint(t *testing.T) {
	sketch := paths.New(t.TempDir())
	require.NoError(t, sketch.Join("sketch.ino").WriteFile([]byte("void setup() {}")))

	hash, err := sketchFingerprint(sketch, "a:b:c", false, "1.0.0")
	require.NoError(t, err)
	same, err := sketchFingerprint(sketch, "a:b:c", false, "1.0.0")
	require.NoError(t, err)
	require.Equal(t, hash, same)

	otherPlatform, err := sketchFingerprint(sketch, "a:b:c", false, "1.0.1")
	require.NoError(t, err)
	require.NotEqual(t, hash, otherPlatform)

	require.NoError(t, sketch.Join("sketch.ino").WriteFile([]byte("void setup() { }")))
	changed, err := sketchFingerprint(sketch, "a:b:c", false, "1.0.0")
	require.NoError(t, err)
	require.NotEqual(t, hash, changed)
}

func TestSketchBuildUpToDate(t *testing.T) {
	sketch := paths.New("sketch")
	build := paths.New(t.TempDir())
	require.False(t, sketchBuildUpToDate(build, "h1"))

	require.NoError(t, build.Join("sketch.ino.elf").WriteFile([]byte("elf")))
	require.NoError(t, saveSketchFingerprint(build, sketch, "h1"))
	require.True(t, sketchBuildUpToDate(build, "h1"))
	require.False(t, sketchBuildUpToDate(build, "h2"))

	require.NoError(t, build.Join("sketch.ino.elf").Remove())
	require.False(t, sketchBuildUpToDate(build, "h1"))
}

func TestCanSkipSketchBuild(t *testing.T) {
	version := "1.0.0"
	require.True(t, canSkipSketchBuild(&rpc.SketchProfile{
		Platforms: []*rpc.ProfilePlatformReference{{Id: "arduino:zephyr"}},
		Libraries: []*rpc.ProfileLibraryReference{{Library: &rpc.ProfileLibraryReference_IndexLibrary_{
			IndexLibrary: &rpc.ProfileLibraryReference_IndexLibrary{Name: "lib", Version: "1.0.0"},
		}}},
	}))
	require.False(t, canSkipSketchBuild(nil))
	require.False(t, canSkipSketchBuild(&rpc.SketchProfile{
		Platforms: []*rpc.ProfilePlatformReference{{Id: "arduino:zephyr", Version: &version}},
	}))
	require.False(t, canSkipSketchBuild(&rpc.SketchProfile{
		Libraries: []*rpc.ProfileLibraryReference{{Library: &rpc.ProfileLibraryReference_LocalLibrary_{
			LocalLibrary: &rpc.ProfileLibraryReference_LocalLibrary{Path: "../lib"},
		}}},
	}))
}
