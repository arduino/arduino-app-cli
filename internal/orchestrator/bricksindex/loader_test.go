// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"testing"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/platform"
)

func writeInstalledBrick(t *testing.T, bricksDir *paths.Path, folder, config string) {
	t.Helper()
	dir := bricksDir.Join(folder)
	require.NoError(t, dir.MkdirAll())
	if config != "" {
		// The brick is in src/<namespace>/<name>/, the two folders above the version.
		srcDir := dir.Join(releaseSrcDir, dir.Parent().Parent().Base(), dir.Parent().Base())
		require.NoError(t, srcDir.MkdirAll())
		require.NoError(t, srcDir.Join(brickConfigFileName).WriteFile([]byte(config)))
	}
}

func TestInstalledBricks(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	write := func(folder, config string) { writeInstalledBrick(t, bricksDir, folder, config) }
	write("acme/camera/1.10.0", "id: acme:camera\nname: Camera\n")
	write("acme/camera/1.2.0", "id: acme:camera\nname: Camera\n")
	write("acme/camera/1.11.0", "id: acme:other\n") // declares another id: skipped
	write("acme/audio/1.0.0", "id: acme:audio\nname: Audio\n")
	require.NoError(t, bricksDir.Join("acme", "audio", "1.0.0", "docs").MkdirAll())
	require.NoError(t, bricksDir.Join("acme", "audio", "1.0.0", "docs", "API.md").WriteFile([]byte("api")))
	write("acme/wrong/1.0.0", "id: acme:other\n")         // declares another id
	write("acme/missing/1.0.0", "")                       // no brick_config.yaml
	write("acme/camera/notes", "id: acme:camera\n")       // not created by install
	write("acme/camera@1.0.0", "id: acme:camera\n")       // old layout
	write("acme/Camera/1.0.0", "id: acme:Camera\n")       // invalid name
	write(".install-123/x/1.0.0", "id: .install-123:x\n") // temporary folder

	installed := (&BricksIndex{installed: loadInstalledBricks(platform.Platform{}, bricksDir)}).installedBricks()
	got := make([]string, 0, len(installed))
	for _, b := range installed {
		require.Equal(t, Index, b.Source)
		got = append(got, b.ID+"@"+b.Version+" "+b.Name)
	}
	require.Equal(t, []string{
		"acme:audio@1.0.0 Audio",
		"acme:camera@1.10.0 Camera",
	}, got)
	audioDir := bricksDir.Join("acme", "audio", "1.0.0")
	require.Equal(t, audioDir.Join("src", "acme", "audio").String(), installed[0].FullPath.String())
	require.Equal(t, audioDir.Join("src", "acme", "audio", "README.md").String(), installed[0].ReadmeFile.String())
	require.Equal(t, audioDir.Join("examples").String(), installed[0].ExamplesPath.String())
	require.Equal(t, audioDir.Join("docs", "API.md").String(), installed[0].DocsAPIPath.String())

	require.Empty(t, (&BricksIndex{installed: loadInstalledBricks(platform.Platform{}, bricksDir.Join("missing"))}).installedBricks())
}

func TestBricksIndexInstalledBricks(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	write := func(folder, config string) { writeInstalledBrick(t, bricksDir, folder, config) }
	write("acme/camera/1.2.0", "id: acme:camera\nname: Camera\n")
	write("acme/camera/1.10.0", "id: acme:camera\nname: Camera\nsupported_boards: [unoq]\n")
	write("acme/camera/2.0.0", "id: acme:camera\nname: Camera\nsupported_boards: [ventunoq]\n")
	write("acme/other_board/1.0.0", "id: acme:other_board\nname: Other\nsupported_boards: [ventunoq]\n")
	write("arduino/builtin/1.0.0", "id: arduino:builtin\nname: Installed copy\n")

	index := &BricksIndex{
		BuiltInBricks: []Brick{{ID: "arduino:builtin", Name: "Built-in"}},
		platform:      platform.Platform{BoardName: "unoq"},
		installed:     loadInstalledBricks(platform.Platform{BoardName: "unoq"}, bricksDir),
	}

	t.Run("latest supported version", func(t *testing.T) {
		brick, ok := index.FindBrickByID("acme:camera")
		require.True(t, ok)
		require.Equal(t, "1.10.0", brick.Version)
		require.Equal(t, Index, brick.Source)
	})

	t.Run("no supported version", func(t *testing.T) {
		_, ok := index.FindBrickByID("acme:other_board")
		require.False(t, ok)
	})

	t.Run("built-in bricks take precedence", func(t *testing.T) {
		brick, ok := index.FindBrickByID("arduino:builtin")
		require.True(t, ok)
		require.Equal(t, "Built-in", brick.Name)
	})

	t.Run("list", func(t *testing.T) {
		bricks := index.ListBricks()
		got := make([]string, 0, len(bricks))
		for _, b := range bricks {
			got = append(got, b.ID+"@"+b.Version)
		}
		require.Equal(t, []string{"arduino:builtin@", "acme:camera@1.10.0"}, got)
	})

	t.Run("installed versions", func(t *testing.T) {
		require.Equal(t, []string{"1.10.0", "1.2.0"}, index.InstalledVersions("acme:camera"), "2.0.0 does not support the board")
		require.Empty(t, index.InstalledVersions("acme:other_board"))
		require.Empty(t, index.InstalledVersions("acme:missing"))
	})

	t.Run("all installed versions", func(t *testing.T) {
		bricks := index.AllInstalledBricks()
		got := make([]string, 0, len(bricks))
		for _, b := range bricks {
			got = append(got, b.ID+"@"+b.Version)
		}
		require.Equal(t, []string{
			"acme:camera@1.2.0", "acme:camera@1.10.0", "acme:camera@2.0.0",
			"acme:other_board@1.0.0",
			"arduino:builtin@1.0.0",
		}, got)
	})

	t.Run("the index does not read the disk", func(t *testing.T) {
		// A brick installed after loading is in the next load only (see TestLoaderLoad).
		write("acme/audio/1.0.0", "id: acme:audio\nname: Audio\n")
		_, ok := index.FindBrickByID("acme:audio")
		require.False(t, ok)
	})

	t.Run("no installed bricks", func(t *testing.T) {
		index := &BricksIndex{}
		_, ok := index.FindBrickByID("acme:camera")
		require.False(t, ok)
		require.Empty(t, index.ListBricks())
	})
}

func TestListInstalledVersions(t *testing.T) {
	bricksDir := installedBricks(t, "acme/camera/1.10.0", "acme/camera/1.2.0", "acme/camera/notes", "acme/camera2/1.0.0")
	names := func(versions []*semver.Version) []string {
		res := make([]string, 0, len(versions))
		for _, v := range versions {
			res = append(res, v.String())
		}
		return res
	}

	versions, err := ListInstalledVersions(bricksDir, "acme:camera", nil)
	require.NoError(t, err)
	require.Equal(t, []string{"1.2.0", "1.10.0"}, names(versions))

	versions, err = ListInstalledVersions(bricksDir, "acme:camera", semver.MustParse("1.2"))
	require.NoError(t, err)
	require.Equal(t, []string{"1.2.0"}, names(versions))

	versions, err = ListInstalledVersions(bricksDir, "acme:camera", semver.MustParse("2.0.0"))
	require.NoError(t, err)
	require.Empty(t, versions)

	versions, err = ListInstalledVersions(paths.New(t.TempDir(), "missing"), "acme:camera", nil)
	require.NoError(t, err)
	require.Empty(t, versions)

	_, err = ListInstalledVersions(bricksDir, "camera", nil)
	require.ErrorContains(t, err, "invalid brick id")
}

func TestLoaderLoad(t *testing.T) {
	assetDir := paths.New(t.TempDir())
	require.NoError(t, WriteBricksList(assetDir, []Brick{{ID: "arduino:builtin", Name: "Built-in"}}))
	bricksDir := paths.New(t.TempDir())
	writeInstalledBrick(t, bricksDir, "acme/camera/1.0.0", "id: acme:camera\nname: Camera\n")

	loader, err := NewLoader(platform.Platform{BoardName: "unoq"}, assetDir, bricksDir, nil)
	require.NoError(t, err)
	index := loader.Load()
	_, found := index.FindBrickByID("arduino:builtin")
	require.True(t, found)
	_, found = index.FindBrickByID("acme:camera")
	require.True(t, found)
	require.Equal(t, bricksDir, index.InstalledDir())

	// A brick installed after a load is in the next load only.
	writeInstalledBrick(t, bricksDir, "acme/audio/1.0.0", "id: acme:audio\nname: Audio\n")
	_, found = index.FindBrickByID("acme:audio")
	require.False(t, found)
	_, found = loader.Load().FindBrickByID("acme:audio")
	require.True(t, found)

	// The built-in bricks are read once, by NewLoader.
	require.NoError(t, WriteBricksList(assetDir, nil))
	_, found = loader.Load().FindBrickByID("arduino:builtin")
	require.True(t, found)
}

func TestLoaderWithoutInstalledBricks(t *testing.T) {
	assetDir := paths.New(t.TempDir())
	require.NoError(t, WriteBricksList(assetDir, []Brick{{ID: "arduino:builtin", Name: "Built-in"}}))

	// No bricks dir: the installed bricks are left out.
	loader, err := NewLoader(platform.Platform{}, assetDir, nil, nil)
	require.NoError(t, err)
	index := loader.Load()
	require.Empty(t, index.AllInstalledBricks())
	require.Nil(t, index.InstalledDir())

	// A bricks dir that does not exist yet: nothing is installed.
	loader, err = NewLoader(platform.Platform{}, assetDir, paths.New(t.TempDir(), "missing"), nil)
	require.NoError(t, err)
	require.Empty(t, loader.Load().AllInstalledBricks())
}

func TestLoaderRemoteIndex(t *testing.T) {
	assetDir := paths.New(t.TempDir())
	require.NoError(t, WriteBricksList(assetDir, nil))
	remoteDir := paths.New(t.TempDir())
	loader, err := NewLoader(platform.Platform{}, assetDir, nil, remoteDir)
	require.NoError(t, err)

	// Never downloaded: no remote bricks.
	index := loader.Load()
	_, err = index.Remote().FindBrick("acme:camera")
	require.ErrorIs(t, err, ErrBrickNotFound)
	require.Empty(t, index.Remote().Search("", platform.Platform{}))
	require.False(t, index.Remote().IsOrphan(Brick{ID: "acme:gone"}))

	// An index downloaded after a load is in the next load only.
	require.NoError(t, remoteDir.Join(RemoteIndexFileName).WriteFile([]byte(validIndex)))
	_, err = index.Remote().FindBrick("acme:camera")
	require.ErrorIs(t, err, ErrBrickNotFound)
	index = loader.Load()
	brick, err := index.Remote().FindBrick("acme:camera")
	require.NoError(t, err)
	require.Equal(t, "Camera Brick", brick.Name)
	require.Len(t, index.Remote().Search("camera", platform.Platform{}), 1)
	require.True(t, index.Remote().IsOrphan(Brick{ID: "acme:gone"}))
	require.False(t, index.Remote().IsOrphan(Brick{ID: "acme:camera"}))

	// An index that cannot be read: no remote bricks.
	require.NoError(t, remoteDir.Join(RemoteIndexFileName).WriteFile([]byte("{")))
	index = loader.Load()
	_, err = index.Remote().FindBrick("acme:camera")
	require.ErrorIs(t, err, ErrBrickNotFound)
	require.Empty(t, index.Remote().Search("", platform.Platform{}))
	require.False(t, index.Remote().IsOrphan(Brick{ID: "acme:gone"}))

	// No remote dir: no remote bricks index.
	loader, err = NewLoader(platform.Platform{}, assetDir, nil, nil)
	require.NoError(t, err)
	_, err = loader.Load().Remote().FindBrick("acme:camera")
	require.ErrorIs(t, err, ErrBrickNotFound)
}

func TestReleaseLoader(t *testing.T) {
	dir := paths.New(t.TempDir())
	require.NoError(t, WriteBricksList(dir, []Brick{{ID: "arduino:web_ui", Name: "Web UI"}}))
	require.NoError(t, WriteFrozenBricksConfig(dir, []Brick{{ID: "acme:hello", Name: "Hello", Source: Index, Version: "1.0.0"}}))
	require.NoError(t, dir.Join(frozenBricksIndexFileName).WriteFile([]byte(validIndex)))
	bricksDir := paths.New(t.TempDir())
	loader, err := NewReleaseLoader(platform.Platform{}, dir, bricksDir)
	require.NoError(t, err)

	// The release answers with its bricks and the part of the bricks index it froze.
	index := loader.Load()
	require.True(t, index.IsBuiltIn("arduino:web_ui"))
	_, found := index.FindBrick("acme:hello", "1.0.0")
	require.True(t, found)
	require.False(t, index.IsInstalled("acme:hello", "1.0.0"))
	brick, err := index.Remote().FindBrick("acme:camera")
	require.NoError(t, err)
	require.Equal(t, "Camera Brick", brick.Name)

	// A brick installed after a load is in the next load only.
	writeInstalledBrick(t, bricksDir, "acme/hello/1.0.0", "id: acme:hello\nname: Hello\n")
	require.False(t, index.IsInstalled("acme:hello", "1.0.0"))
	require.True(t, loader.Load().IsInstalled("acme:hello", "1.0.0"))

	// A missing or invalid frozen bricks index: no remote bricks, and no other index instead.
	for name, content := range map[string]string{"missing": "", "invalid": "{"} {
		t.Run(name, func(t *testing.T) {
			dir := paths.New(t.TempDir())
			if content != "" {
				require.NoError(t, dir.Join(frozenBricksIndexFileName).WriteFile([]byte(content)))
			}
			loader, err := NewReleaseLoader(platform.Platform{}, dir, nil)
			require.NoError(t, err)
			_, err = loader.Load().Remote().FindBrick("acme:camera")
			require.ErrorIs(t, err, ErrBrickNotFound)
		})
	}
}
