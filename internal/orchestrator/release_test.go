// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/types"
	yaml "github.com/goccy/go-yaml"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/pkg/release"
)

func TestWriteReleaseManifest(t *testing.T) {
	releaseDir := paths.New(t.TempDir())
	manifest := ReleaseManifest{
		Schema:    app.ReleaseManifestSchema,
		Name:      "my-app",
		Target:    "unoq",
		CreatedAt: time.Date(2026, 9, 14, 13, 45, 12, 0, time.UTC),
		Notes:     "line one\nline two\n",
	}
	require.NoError(t, writeReleaseManifest(releaseDir, manifest))

	content, err := releaseDir.Join(app.ReleaseManifestFileName).ReadFile()
	require.NoError(t, err)
	// One instant, UTC and to the second, whatever the board the build ran on is set to.
	assert.Contains(t, string(content), "created_at: 2026-09-14T13:45:12Z\n")
	// The note is markdown and is read by people as well, so it keeps its line breaks.
	assert.Contains(t, string(content), "notes: |\n  line one\n  line two\n")

	var read ReleaseManifest
	require.NoError(t, yaml.Unmarshal(content, &read))
	assert.True(t, read.CreatedAt.Equal(manifest.CreatedAt))
	assert.Equal(t, manifest.Notes, read.Notes)
}

func TestWriteReleaseArchive(t *testing.T) {
	stagingDir := paths.New(t.TempDir())
	releaseDir := stagingDir.Join("my-app-1.0.0-unoq")

	write := func(mode os.FileMode, content string, part ...string) {
		t.Helper()
		file := releaseDir.Join(part...)
		require.NoError(t, file.Parent().MkdirAll())
		require.NoError(t, file.WriteFile([]byte(content)))
		require.NoError(t, os.Chmod(file.String(), mode))
	}
	write(0o644, "schema: 1\n", app.ReleaseManifestFileName)
	write(0o644, "name: my-app\n", "src", "app.yaml")
	write(0o755, "#!/bin/sh\n", "src", "python", "run.sh")
	write(0o644, "junk", "src", "__pycache__", "app.pyc")
	write(0o644, "junk", "src", ".cache", "leftover")
	// The archiver always expects these two, written by whatever staged the release.
	write(0o644, "bricks: []\n", release.BricksListFileName)
	write(0o644, "models: []\n", release.ModelsListFileName)
	// A package of the venv may well have a data folder, which must ship.
	write(0o644, "weights", "prebuild", ".venv", "lib", "pkg", "data", "weights.bin")
	write(0o755, "#!/bin/sh\n", "prebuild", ".venv", "bin", "activate")

	// Never walked into, and never followed: the target is archived as it is.
	venvLink := releaseDir.Join("prebuild", ".venv", "bin", "python")
	require.NoError(t, venvLink.Parent().MkdirAll())
	require.NoError(t, os.Symlink("../../../../usr/bin/python3", venvLink.String()))

	archivePath := paths.New(t.TempDir()).Join("my-app-1.0.0-unoq" + release.ReleaseArchiveExt)
	file, err := archivePath.Create()
	require.NoError(t, err)
	require.NoError(t, writeReleaseArchiveTo(releaseDir, file))
	require.NoError(t, file.Close())

	headers := readArchiveHeaders(t, archivePath)
	names := make([]string, 0, len(headers))
	for _, header := range headers {
		names = append(names, header.Name)
	}

	// The reader must get the release facts from the first block, so the manifest comes
	// right after the folder the archive is rooted at.
	require.Greater(t, len(names), 2)
	assert.Equal(t, "my-app-1.0.0-unoq", names[0])
	assert.Equal(t, "my-app-1.0.0-unoq/release.yaml", names[1])

	assert.Contains(t, names, "my-app-1.0.0-unoq/prebuild/.venv/lib/pkg/data/weights.bin")
	for _, name := range names {
		assert.NotContains(t, name, "__pycache__")
		assert.NotContains(t, name, ".cache/")
	}

	byName := make(map[string]*tar.Header, len(headers))
	for _, header := range headers {
		byName[header.Name] = header
		// The install decides who owns the files.
		assert.Zero(t, header.Uid, header.Name)
		assert.Zero(t, header.Gid, header.Name)
		assert.Empty(t, header.Uname, header.Name)
		assert.Empty(t, header.Gname, header.Name)
	}

	// The umask of the build machine is not shipped: nothing of the app is run directly.
	sketchRunner := byName["my-app-1.0.0-unoq/src/python/run.sh"]
	require.NotNil(t, sketchRunner)
	assert.Equal(t, int64(0o644), sketchRunner.Mode&0o777)
	srcDir := byName["my-app-1.0.0-unoq/src"]
	require.NotNil(t, srcDir)
	assert.Equal(t, int64(0o755), srcDir.Mode&0o777)

	// The venv is the exception: its bin scripts need the x bit.
	venvScript := byName["my-app-1.0.0-unoq/prebuild/.venv/bin/activate"]
	require.NotNil(t, venvScript)
	assert.Equal(t, int64(0o755), venvScript.Mode&0o777)

	link := byName["my-app-1.0.0-unoq/prebuild/.venv/bin/python"]
	require.NotNil(t, link)
	assert.Equal(t, byte(tar.TypeSymlink), link.Typeflag)
	assert.Equal(t, "../../../../usr/bin/python3", link.Linkname)
}

func TestAppLayout(t *testing.T) {
	tests := []struct {
		name  string
		entry string
		want  string
	}{
		{name: "the manifest is kept as it is", entry: "release.yaml", want: "release.yaml"},
		{name: "src is the app folder", entry: "src/app.yaml", want: "app.yaml"},
		{name: "prebuild is the cache a start would generate", entry: "prebuild/docker-compose.yaml", want: ".cache/docker-compose.yaml"},
		{name: "data ships at the root and installs as the data folder", entry: "data/db/readings.csv", want: "data/db/readings.csv"},
		{name: "the data folder itself", entry: "data", want: "data"},
		{name: "a model ships beside src and goes to the board", entry: "custom-ei/ei-model-1-2/model.eim", want: "custom-ei/ei-model-1-2/model.eim"},
		{name: "anything else is the release alone", entry: "extra/leftover", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, appLayout(tc.entry))
		})
	}
}

func TestInstallEIModelsMakesTheModelExecutable(t *testing.T) {
	shippedDir := paths.New(t.TempDir()).Join(releaseCustomEIDir)
	shippedModelDir := shippedDir.Join("ei-model-1-2")
	require.NoError(t, shippedModelDir.MkdirAll())
	// As the extraction leaves them: the archive ships every file outside prebuild as not executable.
	require.NoError(t, shippedModelDir.Join("model.eim").WriteFile([]byte("the impulse")))
	require.NoError(t, shippedModelDir.Join("model.yaml").WriteFile([]byte("id: ei-model-1-2\n")))
	eiModelsDir := paths.New(t.TempDir())

	require.NoError(t, installEIModels(shippedDir, eiModelsDir))

	modelFileInfo, err := eiModelsDir.Join("ei-model-1-2", "model.eim").Stat()
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0700), modelFileInfo.Mode().Perm())
	descriptorInfo, err := eiModelsDir.Join("ei-model-1-2", "model.yaml").Stat()
	require.NoError(t, err)
	assert.Zero(t, descriptorInfo.Mode().Perm()&0111, "only the .eim is made executable")
	assert.NoDirExists(t, shippedDir.String())
}

func TestStageReleaseIndexes(t *testing.T) {
	t.Setenv("DOCKER_REGISTRY_BASE", "build.example/")
	cfg := setTestOrchestratorConfig(t)

	// piper-tts-en ships with the board image, ei:efficientnet-b4 is downloaded on install.
	require.NoError(t, cfg.AssetDir().Join("models-list.yaml").WriteFile([]byte(`models:
  - piper-tts-en:
      name: "Piper TTS (English)"
      deployment:
        handler: "ai-hub-handler"
        pre-loaded: true
  - "ei:efficientnet-b4":
      name: "EfficientNet-B4"
      deployment:
        handler: "ei-handler"
  - whisper-base:
      name: "Whisper (base)"
      deployment:
        handler: "ai-hub-handler"
        pre-loaded: true
`)))
	require.NoError(t, cfg.AssetDir().Join("models-handlers.yaml").WriteFile([]byte(`listing:
  image: ${DOCKER_REGISTRY_BASE}models-downloader:listing
  volumes:
    - ${MODELS_PATH}:/models
handlers:
  - ai-hub-handler:
      description: "Handler for models from AI Hub"
      image: ${DOCKER_REGISTRY_BASE}models-downloader:ai-hub
      volumes:
        - ${MODELS_PATH}:/models
      actions:
        - download:
            command: ["/app/ai_hub/download.sh"]
        - delete:
            command: ["/app/ai_hub/delete.sh"]
        - check:
            command: ["/app/ai_hub/check.sh"]
  - ei-handler:
      description: "Handler for models from Edge Impulse"
      image: ${DOCKER_REGISTRY_BASE}models-downloader:ei
      volumes:
        - ${MODELS_PATH}/${models_repository}:/models
        - /cache/a$$b:/cache
      actions:
        - download:
            command: ["/app/edge_impulse/download.sh"]
        - delete:
            command: ["/app/edge_impulse/delete.sh"]
        - check:
            command: ["/app/edge_impulse/check.sh"]
`)))

	// No docker client: the listing does not run, so every model is the declared one.
	modelsIndex, err := modelsindex.Load(unoQPlatform, cfg.AssetDir(), cfg.ModelsDir(), cfg.CustomModelsDir(), nil, cfg)
	require.NoError(t, err)

	localBrick := bricksindex.Brick{ID: "local:my_brick", Source: bricksindex.Local}
	// A brick from the bricks index, installed in the version the app pins it to.
	helloDir := cfg.BricksDir().Join("acme", "hello", "1.0.0", "src", "acme", "hello")
	require.NoError(t, helloDir.MkdirAll())
	require.NoError(t, helloDir.Join("brick_config.yaml").WriteFile([]byte(
		"id: acme:hello\nname: Hello\nvariables:\n  - name: GREETING\n    default_value: hi\n")))
	bricksIndex := (&bricksindex.BricksIndex{
		BuiltInBricks: []bricksindex.Brick{
			{ID: "arduino:tts", Source: bricksindex.BuiltIn, RequireModel: true, ModelName: "piper-tts-en"},
			{ID: "arduino:image_classification", Source: bricksindex.BuiltIn, RequireModel: true, ModelName: "ei:efficientnet-b4"},
			// A brick whose default model the app does not override: a start resolves it
			// from the brick, so the build has to freeze it the same way.
			{ID: "arduino:asr", Source: bricksindex.BuiltIn, RequireModel: true, ModelName: "whisper-base"},
		},
		AppBricks: []bricksindex.Brick{localBrick},
	}).WithInstalledBricks(cfg.BricksDir())
	appToBuild := app.ArduinoApp{
		Name:        "my-app",
		LocalBricks: []bricksindex.Brick{localBrick},
		Descriptor: app.AppDescriptor{Bricks: []app.Brick{
			{ID: localBrick.ID},
			{ID: "arduino:tts", Model: "piper-tts-en"},
			{ID: "arduino:image_classification", Model: "ei:efficientnet-b4"},
			{ID: "arduino:asr"},
			{ID: "acme:hello", Version: "1.0.0"},
		}},
	}

	prebuildDir := paths.New(t.TempDir())
	eiModelsDir := paths.New(t.TempDir()).Join(releaseCustomEIDir)
	require.NoError(t, stageReleaseIndexes(context.Background(), prebuildDir, eiModelsDir, appToBuild, bricksIndex, modelsIndex, cfg, types.Mapping{}))

	content, err := prebuildDir.Join("bricks-list.yaml").ReadFile()
	require.NoError(t, err)
	var bricks bricksindex.YamlBricksIndex
	require.NoError(t, yaml.Unmarshal(content, &bricks))
	// The brick the app brings along ships in src, so the index does not state it, and the
	// one from the bricks index is frozen apart.
	assert.Equal(t, []string{"arduino:tts", "arduino:image_classification", "arduino:asr"},
		[]string{bricks.Bricks[0].ID, bricks.Bricks[1].ID, bricks.Bricks[2].ID})
	assert.Len(t, bricks.Bricks, 3)

	// The board reads the frozen bricks back as the release ships them.
	frozenBricks, err := bricksindex.LoadRelease(platform.Platform{}, prebuildDir, nil)
	require.NoError(t, err)
	hello, found := frozenBricks.FindBrick("acme:hello", "1.0.0")
	require.True(t, found)
	assert.Equal(t, []bricksindex.BrickVariable{{Name: "GREETING", DefaultValue: "hi"}}, hello.Variables)
	assert.False(t, frozenBricks.IsBuiltIn("acme:hello"))

	// The frozen index is read back the way a board reads its own.
	frozen, err := modelsindex.Load(unoQPlatform, prebuildDir, cfg.ModelsDir(), cfg.CustomModelsDir(), nil, cfg)
	require.NoError(t, err)
	assert.True(t, frozen.IsKnown("ei:efficientnet-b4"))
	assert.True(t, frozen.IsKnown("piper-tts-en"), "built-in models should be included in the frozen index")
	assert.True(t, frozen.IsKnown("whisper-base"), "a brick's default model should be included in the frozen index")

	handler, found := frozen.Handlers.GetHandlerByID("ei-handler")
	require.True(t, found)
	// The image is the one the build resolved, not a reference the board answers.
	assert.Equal(t, "build.example/models-downloader:ei", handler.Image)
	// The board substitutes the volumes once more: a literal $$ must still be there.
	assert.Contains(t, modelsindex.ResolveVarsSlice(handler.Volumes, nil), "/cache/a$b:/cache")
	_, found = frozen.Handlers.GetHandlerByID("ai-hub-handler")
	assert.True(t, found, "handlers of built-in models should be included in the frozen index")
}

func TestPinReleaseBricks(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	require.NoError(t, cfg.AssetDir().Join("bricks-list.yaml").WriteFile([]byte("bricks:\n  - id: arduino:web_ui\n    name: Web UI\n")))
	index := `{"bricks": [{"id": "acme:hello", "namespace": "acme", "releases": [
		{"version": "1.0.0", "url": "https://example.com/1.0.0.zip", "hash": "` + strings.Repeat("0", 64) + `", "size": 1, "supported_boards": ["unoq", "ventunoq"]},
		{"version": "1.2.0", "url": "https://example.com/1.2.0.zip", "hash": "` + strings.Repeat("0", 64) + `", "size": 1, "supported_boards": ["unoq"]}]}]}`
	require.NoError(t, cfg.BricksIndexDir().MkdirAll())
	require.NoError(t, cfg.BricksIndexDir().Join(bricksindex.RemoteIndexFileName).WriteFile([]byte(index)))
	remote, err := bricksindex.LoadRemoteIndex(cfg.BricksIndexDir())
	require.NoError(t, err)
	// Both versions are installed, so that nothing is downloaded, with the boards the index lists.
	installBrick := func(t *testing.T, id, version, boards string) {
		namespace, name, _ := strings.Cut(id, ":")
		dir := cfg.BricksDir().Join(namespace, name, version, "src", namespace, name)
		require.NoError(t, dir.MkdirAll())
		require.NoError(t, dir.Join("brick_config.yaml").WriteFile([]byte("id: "+id+"\nname: "+name+"\nsupported_boards: "+boards+"\n")))
	}
	installBrick(t, "acme:hello", "1.0.0", "[unoq, ventunoq]")
	installBrick(t, "acme:hello", "1.2.0", "[unoq]")
	localBricks := []bricksindex.Brick{{ID: "my-brick"}}
	targetIndex := func(t *testing.T, board string) (*bricksindex.BricksIndex, platform.Platform) {
		plat, ok := platform.ForBoard(board)
		require.True(t, ok)
		index, err := bricksindex.Load(plat, cfg.AssetDir())
		require.NoError(t, err)
		return index.WithInstalledBricks(cfg.BricksDir()).WithAppBricks(localBricks), plat
	}

	t.Run("an unpinned brick is pinned to the latest installed version that supports the target", func(t *testing.T) {
		appToBuild := app.ArduinoApp{
			Descriptor:  app.AppDescriptor{Bricks: []app.Brick{{ID: "arduino:web_ui"}, {ID: "my-brick"}, {ID: "acme:hello"}}},
			LocalBricks: localBricks,
		}
		target, plat := targetIndex(t, platform.BoardUnoQ)
		bricks, missing, err := pinReleaseBricks(cfg, appToBuild, target, remote, plat)
		require.NoError(t, err)
		assert.Equal(t, []app.Brick{{ID: "arduino:web_ui"}, {ID: "my-brick"}, {ID: "acme:hello", Version: "1.2.0"}}, bricks)
		assert.Empty(t, missing)
		assert.Empty(t, appToBuild.Descriptor.Bricks[2].Version, "the app is not modified")
	})

	t.Run("an unpinned brick whose latest installed version does not support the target gets the latest for the target", func(t *testing.T) {
		appToBuild := app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "acme:hello"}}}}
		target, plat := targetIndex(t, platform.BoardVentunoQ)
		bricks, missing, err := pinReleaseBricks(cfg, appToBuild, target, remote, plat)
		require.NoError(t, err)
		assert.Equal(t, []app.Brick{{ID: "acme:hello", Version: "1.0.0"}}, bricks)
		assert.Empty(t, missing)
	})

	t.Run("a pinned version that is not installed is missing, and is not installed", func(t *testing.T) {
		appToBuild := app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "acme:hello", Version: "1.1.0"}}}}
		target, plat := targetIndex(t, platform.BoardVentunoQ)
		bricks, missing, err := pinReleaseBricks(cfg, appToBuild, target, remote, plat)
		require.NoError(t, err)
		assert.Equal(t, []app.Brick{{ID: "acme:hello", Version: "1.1.0"}}, bricks)
		assert.Equal(t, []app.Brick{{ID: "acme:hello", Version: "1.1.0"}}, missing)
		assert.False(t, cfg.BricksDir().Join("acme", "hello", "1.1.0").Exist())
	})

	t.Run("a pinned version must support the target", func(t *testing.T) {
		appToBuild := app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "acme:hello", Version: "1.2.0"}}}}
		target, plat := targetIndex(t, platform.BoardVentunoQ)
		bricks, _, err := pinReleaseBricks(cfg, appToBuild, target, remote, plat)
		require.NoError(t, err)
		_, err = freezeBricksIndex(remote, bricks, target, plat)
		require.ErrorIs(t, err, ErrBadRequest)
		require.ErrorIs(t, err, bricksindex.ErrUnsupportedBoard)
		assert.ErrorContains(t, err, "acme:hello@1.2.0 does not support ventunoq")
	})

	t.Run("an installed brick the bricks index no longer lists cannot be released", func(t *testing.T) {
		installBrick(t, "acme:gone", "2.0.0", "[unoq, ventunoq]")
		t.Cleanup(func() { require.NoError(t, cfg.BricksDir().Join("acme", "gone").RemoveAll()) })

		appToBuild := app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "acme:gone"}, {ID: "acme:hello", Version: "1.0.0"}}}}
		target, plat := targetIndex(t, platform.BoardVentunoQ)
		// It is pinned to the installed version, but the board would have nothing to install it from.
		bricks, missing, err := pinReleaseBricks(cfg, appToBuild, target, remote, plat)
		require.NoError(t, err)
		assert.Equal(t, []app.Brick{{ID: "acme:gone", Version: "2.0.0"}, {ID: "acme:hello", Version: "1.0.0"}}, bricks)
		assert.Empty(t, missing)
		_, err = freezeBricksIndex(remote, bricks, target, plat)
		require.ErrorIs(t, err, ErrBadRequest)
		require.ErrorIs(t, err, bricksindex.ErrBrickNotFound)
		assert.ErrorContains(t, err, "acme:gone")
	})

	t.Run("a pinned version that supports the target is kept", func(t *testing.T) {
		appToBuild := app.ArduinoApp{Descriptor: app.AppDescriptor{Bricks: []app.Brick{{ID: "acme:hello", Version: "1.0.0"}}}}
		target, plat := targetIndex(t, platform.BoardVentunoQ)
		bricks, missing, err := pinReleaseBricks(cfg, appToBuild, target, remote, plat)
		require.NoError(t, err)
		assert.Equal(t, []app.Brick{{ID: "acme:hello", Version: "1.0.0"}}, bricks)
		assert.Empty(t, missing)
	})

	t.Run("the latest version for the target need not be installed", func(t *testing.T) {
		// Resolved alone: the install would download the archive.
		remoteIndex := &bricksindex.RemoteIndex{Bricks: []bricksindex.RemoteBrick{{ID: "acme:hello", Releases: []bricksindex.RemoteRelease{
			{Version: semver.MustParse("1.0.0"), SupportedBoards: []string{"unoq", "ventunoq"}},
			{Version: semver.MustParse("1.1.0"), SupportedBoards: []string{"ventunoq"}},
			{Version: semver.MustParse("1.2.0"), SupportedBoards: []string{"unoq"}},
		}}}}
		target, plat := targetIndex(t, platform.BoardVentunoQ)
		version, err := releaseBrickVersion(cfg, target, remoteIndex, app.Brick{ID: "acme:hello"}, plat)
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", version.String())
	})
}

func TestFreezeBricksIndex(t *testing.T) {
	remoteRelease := func(version string, boards ...string) bricksindex.RemoteRelease {
		return bricksindex.RemoteRelease{
			Version: semver.MustParse(version), URL: "https://example.com/hello-" + version + ".zip",
			Hash: strings.Repeat("0", 64), Size: 1, SupportedBoards: boards,
		}
	}
	remote := &bricksindex.RemoteIndex{Bricks: []bricksindex.RemoteBrick{
		{ID: "acme:hello", Namespace: "acme", Name: "Hello", Releases: []bricksindex.RemoteRelease{
			remoteRelease("1.0.0", "unoq", "ventunoq"), remoteRelease("1.2.0", "unoq"),
		}},
		{ID: "acme:other", Namespace: "acme", Name: "Other", Releases: []bricksindex.RemoteRelease{remoteRelease("1.0.0")}},
	}}
	target := (&bricksindex.BricksIndex{BuiltInBricks: []bricksindex.Brick{{ID: "arduino:web_ui"}}}).
		WithAppBricks([]bricksindex.Brick{{ID: "my-brick"}})
	unoQ, ok := platform.ForBoard(platform.BoardUnoQ)
	require.True(t, ok)

	// Only the bricks from the bricks index, each with only the release it is pinned to.
	bricks := []app.Brick{{ID: "arduino:web_ui"}, {ID: "my-brick"}, {ID: "acme:hello", Version: "1.0.0"}}
	frozen, err := freezeBricksIndex(remote, bricks, target, unoQ)
	require.NoError(t, err)
	require.Len(t, frozen.Bricks, 1)
	assert.Equal(t, "acme:hello", frozen.Bricks[0].ID)
	assert.Equal(t, "Hello", frozen.Bricks[0].Name)
	require.Len(t, frozen.Bricks[0].Releases, 1)
	assert.Equal(t, "1.0.0", frozen.Bricks[0].Releases[0].Version.String())
	assert.Len(t, remote.Bricks[0].Releases, 2, "the bricks index is not modified")

	// The board reads back the release it installs the brick from.
	dir := paths.New(t.TempDir())
	require.NoError(t, bricksindex.WriteFrozenBricksIndex(dir, frozen))
	loaded, err := bricksindex.LoadFrozenBricksIndex(dir)
	require.NoError(t, err)
	_, frozenRelease, err := loaded.FindBrickRelease("acme:hello", semver.MustParse("1.0.0"), unoQ)
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/hello-1.0.0.zip", frozenRelease.URL)
	_, err = loaded.FindBrick("acme:other")
	require.ErrorIs(t, err, bricksindex.ErrBrickNotFound)

	// A release without bricks from the bricks index freezes an empty index.
	empty, err := freezeBricksIndex(nil, []app.Brick{{ID: "arduino:web_ui"}}, target, unoQ)
	require.NoError(t, err)
	require.NoError(t, bricksindex.WriteFrozenBricksIndex(dir, empty))
	data, err := dir.Join("frozen-bricks-index.json").ReadFile()
	require.NoError(t, err)
	assert.Contains(t, string(data), `"bricks": []`)

	// The board installs from the frozen release, so it must be listed and support the target.
	ventunoQ, ok := platform.ForBoard(platform.BoardVentunoQ)
	require.True(t, ok)
	_, err = freezeBricksIndex(remote, []app.Brick{{ID: "acme:hello", Version: "1.2.0"}}, target, ventunoQ)
	require.ErrorIs(t, err, ErrBadRequest)
	require.ErrorIs(t, err, bricksindex.ErrUnsupportedBoard)
	_, err = freezeBricksIndex(remote, []app.Brick{{ID: "acme:hello", Version: "1.1.0"}}, target, unoQ)
	require.ErrorIs(t, err, ErrBadRequest)
	require.ErrorIs(t, err, bricksindex.ErrReleaseNotFound)
}

func TestBuildSketch(t *testing.T) {
	// Never the real data dir: the arduino-cli writes into it as soon as it starts.
	t.Setenv("ARDUINO_DIRECTORIES_DATA", t.TempDir())
	noProgress := func(StreamMessage) {}

	t.Run("a python-only app has no sketch to build", func(t *testing.T) {
		pythonApp, err := app.Load(createTestAppPythonOnly(t))
		require.NoError(t, err)
		_, hasSketch := pythonApp.GetSketchPath()
		require.False(t, hasSketch, "this is the gate BuildRelease builds the sketch on")

		destPath := paths.New(t.TempDir())
		err = buildSketch(context.Background(), pythonApp, unoQPlatform, paths.New(t.TempDir()), destPath, false, noProgress)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no sketch path found")
		assert.False(t, destPath.Join("sketch.fw").Exist(), "no firmware without a sketch")
	})

	t.Run("a sketch is built from its default profile", func(t *testing.T) {
		sketchApp, err := app.Load(createTestAppWithSketch(t))
		require.NoError(t, err)
		_, hasSketch := sketchApp.GetSketchPath()
		require.True(t, hasSketch)

		// The compile needs the platform of the profile, so the build stops here.
		destPath := paths.New(t.TempDir())
		err = buildSketch(context.Background(), sketchApp, unoQPlatform, paths.New(t.TempDir()), destPath, false, noProgress)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no default profile")
		assert.False(t, destPath.Join("sketch.fw").Exist())
	})
}

// createTestAppWithSketch is createTestAppPythonOnly with a sketch, whose
// sketch.yaml names no default profile.
func createTestAppWithSketch(t *testing.T) *paths.Path {
	appPath := createTestAppPythonOnly(t)

	sketchDir := appPath.Join("sketch")
	require.NoError(t, sketchDir.MkdirAll())
	require.NoError(t, sketchDir.Join("sketch.ino").WriteFile([]byte("void setup() {}\nvoid loop() {}\n")))
	require.NoError(t, sketchDir.Join("sketch.yaml").WriteFile([]byte(`profiles:
  default:
    platforms:
      - platform: arduino:zephyr
    libraries:
`)))
	return appPath
}

func readArchiveHeaders(t *testing.T, archivePath *paths.Path) []*tar.Header {
	t.Helper()

	file, err := archivePath.Open()
	require.NoError(t, err)
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	require.NoError(t, err)
	defer gzipReader.Close()

	var headers []*tar.Header
	tarReader := tar.NewReader(gzipReader)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return headers
		}
		require.NoError(t, err)
		require.False(t, strings.HasPrefix(header.Name, "/"))
		headers = append(headers, header)
	}
}

func TestRemoveBuildBricks(t *testing.T) {
	bricksDir := paths.New(t.TempDir())
	install := func(t *testing.T, id, version string) *paths.Path {
		namespace, name, _ := strings.Cut(id, ":")
		dir := bricksDir.Join(namespace, name, version)
		require.NoError(t, dir.Join("src", namespace, name).MkdirAll())
		return dir
	}

	t.Run("only the versions the build installed are removed", func(t *testing.T) {
		kept := install(t, "acme:hello", "1.0.0")
		built := install(t, "acme:hello", "1.2.0")
		other := install(t, "acme:other", "2.0.0")
		removeBuildBricks(t.Context(), &fakeContainerClient{}, bricksDir, []app.Brick{
			{ID: "acme:hello", Version: "1.2.0"},
			// A brick the install did not get to is skipped.
			{ID: "acme:never", Version: "1.0.0"},
		})
		assert.True(t, kept.Exist())
		assert.False(t, built.Exist())
		assert.True(t, other.Exist())
	})

	t.Run("a version an app uses is kept", func(t *testing.T) {
		used := install(t, "acme:camera", "1.0.0")
		running := []container.Summary{{
			Labels: map[string]string{DockerAppPathLabel: "/apps/demo"},
			State:  container.StateRunning,
			Mounts: []container.MountPoint{{Source: used.Join("src", "acme", "camera").String()}},
		}}
		removeBuildBricks(t.Context(), &fakeContainerClient{containers: running}, bricksDir, []app.Brick{{ID: "acme:camera", Version: "1.0.0"}})
		assert.True(t, used.Exist())
	})

	t.Run("without docker nothing is removed", func(t *testing.T) {
		dir := install(t, "acme:radio", "1.0.0")
		removeBuildBricks(t.Context(), &fakeContainerClient{err: errors.New("docker unreachable")}, bricksDir, []app.Brick{{ID: "acme:radio", Version: "1.0.0"}})
		assert.True(t, dir.Exist())
	})
}

func TestInstallReleaseRefusesBadArchives(t *testing.T) {
	manifest := func(target string) releaseEntry {
		return releaseEntry{"my-release/" + app.ReleaseManifestFileName, "schema: 1\nname: my-app\ntarget: " + target + "\n"}
	}
	validApp := []releaseEntry{
		{"my-release/src/app.yaml", "name: my-app\n"},
		{"my-release/src/python/main.py", "print('hi')\n"},
	}
	tests := []struct {
		name      string
		entries   []releaseEntry
		installed bool
		wantErr   error
		wantMsg   string
		wantKind  error
	}{
		{name: "empty archive", wantErr: ErrBadRequest, wantMsg: "is empty", wantKind: ErrArchiveRejected},
		{name: "rooted outside", entries: []releaseEntry{{"../my-release/app.yaml", "x"}}, wantErr: ErrBadRequest, wantMsg: "not rooted at a single release folder", wantKind: ErrArchiveRejected},
		{name: "two roots", entries: []releaseEntry{manifest("unoq"), {"other/app.yaml", "x"}}, wantErr: ErrBadRequest, wantMsg: "not rooted at a single release folder", wantKind: ErrArchiveRejected},
		{name: "invalid name", entries: []releaseEntry{{"-my-release/app.yaml", "x"}}, wantErr: ErrBadRequest, wantMsg: "is not valid", wantKind: ErrArchiveRejected},
		{name: "no manifest", entries: validApp, wantErr: ErrBadRequest, wantMsg: "no release manifest", wantKind: ErrAppYamlInvalid},
		{name: "other board", entries: append([]releaseEntry{manifest("ventunoq")}, validApp...), wantErr: ErrBadRequest, wantMsg: "built for ventunoq", wantKind: ErrAppNotCompatible},
		{name: "duplicate entry", entries: []releaseEntry{validApp[0], validApp[0]}, wantErr: ErrExtraction, wantMsg: "failed to extract"},
		{name: "already installed", entries: append([]releaseEntry{manifest("unoq")}, validApp...), installed: true, wantErr: ErrAppAlreadyExists},
		// The archive holds no manifest: only a check before extracting can say it is installed.
		{name: "already installed, refused before extracting", entries: validApp, installed: true, wantErr: ErrAppAlreadyExists},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := setTestOrchestratorConfig(t)
			require.NoError(t, cfg.ReleasesDir().MkdirAll())
			if tc.installed {
				require.NoError(t, cfg.ReleasesDir().Join("my-release").Mkdir())
			}
			archive := writeTestReleaseArchive(t, tc.entries...)

			_, err := InstallRelease(t.Context(), nil, nil, archive, nil, cfg, unoQPlatform, false, nil)
			require.ErrorIs(t, err, tc.wantErr)
			assert.ErrorContains(t, err, tc.wantMsg)
			if tc.wantKind != nil {
				assert.ErrorIs(t, err, tc.wantKind)
			}

			left, err := cfg.ReleasesDir().ReadDir()
			require.NoError(t, err)
			for _, p := range left {
				assert.False(t, app.IsTmpAppDir(p), "the staging dir %s should be removed", p.Base())
			}
		})
	}
}

func TestReadReleaseName(t *testing.T) {
	tests := []struct {
		name    string
		entries []releaseEntry
		want    string
		wantErr string
	}{
		{name: "root folder", entries: []releaseEntry{{name: "my-release/"}, {name: "my-release/src/"}}, want: "my-release"},
		{name: "leading dot slash", entries: []releaseEntry{{name: "./my-release/src/"}}, want: "my-release"},
		{name: "empty", wantErr: "is empty"},
		{name: "dot", entries: []releaseEntry{{name: "./"}}, wantErr: "not rooted at a single release folder"},
		{name: "parent", entries: []releaseEntry{{name: "../my-release/"}}, wantErr: "not rooted at a single release folder"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, err := readReleaseName(writeTestReleaseArchive(t, tc.entries...))
			if tc.wantErr != "" {
				require.ErrorIs(t, err, ErrBadRequest)
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, name)
		})
	}

	t.Run("not a gzip", func(t *testing.T) {
		archive := paths.New(t.TempDir()).Join("release.tar.gz")
		require.NoError(t, archive.WriteFile([]byte("not a gzip")))
		_, err := readReleaseName(archive)
		require.ErrorIs(t, err, ErrBadRequest)
	})

	t.Run("empty file", func(t *testing.T) {
		archive := paths.New(t.TempDir()).Join("release.tar.gz")
		require.NoError(t, archive.WriteFile(nil))
		_, err := readReleaseName(archive)
		require.ErrorIs(t, err, ErrBadRequest)
	})

	t.Run("truncated", func(t *testing.T) {
		archive := writeTestReleaseArchive(t, releaseEntry{name: "my-release/app.yaml", content: strings.Repeat("x", 4096)})
		content, err := archive.ReadFile()
		require.NoError(t, err)
		require.NoError(t, archive.WriteFile(content[:20]))
		_, err = readReleaseName(archive)
		require.ErrorIs(t, err, ErrBadRequest)
	})

	t.Run("a file cut short is a rejected archive", func(t *testing.T) {
		// Random content, so that half of the compressed file ends inside of it.
		content := make([]byte, 1<<20)
		_, _ = rand.Read(content)
		archive := writeTestReleaseArchive(t, releaseEntry{name: "my-release/src/data.bin", content: string(content)})
		compressed, err := archive.ReadFile()
		require.NoError(t, err)
		require.NoError(t, archive.WriteFile(compressed[:len(compressed)/2]))

		err = extractRelease(archive, "my-release", paths.New(t.TempDir()), appLayout)
		require.ErrorIs(t, err, ErrArchiveRejected)
		assert.NotErrorIs(t, err, ErrExtraction)
	})

	t.Run("a read failure is not a bad request", func(t *testing.T) {
		// A folder opens, but cannot be read as a file.
		_, err := readReleaseName(paths.New(t.TempDir()))
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrBadRequest)
	})
}

type releaseEntry struct{ name, content string }

// writeTestReleaseArchive writes a .tar.gz of the entries, a name ending in / being a folder.
func writeTestReleaseArchive(t *testing.T, entries ...releaseEntry) *paths.Path {
	t.Helper()
	archive := paths.New(t.TempDir()).Join("release.tar.gz")
	file, err := archive.Create()
	require.NoError(t, err)
	defer file.Close()
	gzipWriter := gzip.NewWriter(file)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, e := range entries {
		header := &tar.Header{Name: e.name, Mode: 0644, Size: int64(len(e.content)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(e.name, "/") {
			header = &tar.Header{Name: e.name, Mode: 0755, Typeflag: tar.TypeDir}
		}
		require.NoError(t, tarWriter.WriteHeader(header))
		_, err := tarWriter.Write([]byte(e.content))
		require.NoError(t, err)
	}
	require.NoError(t, tarWriter.Close())
	require.NoError(t, gzipWriter.Close())
	return archive
}
