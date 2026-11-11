// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/flags"
	gCmp "github.com/google/go-cmp/cmp"
	"github.com/moby/moby/api/types/container"
	dockerClient "github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.bug.st/f"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

var unoQPlatform = platform.Platform{BoardName: "unoq"}

func TestCreateAppAlreadyExisting(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	existingApp, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "existing-app"}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.NoError(t, err)

	_, err = appbook.CreateApp(appbook.CreateAppRequest{Name: "existing-app"}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.ErrorIs(t, err, ErrAppAlreadyExists)
	require.Contains(t, err.Error(), existingApp.ID.String())
}

func TestCreateAppWithBricks(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)
	bricksIndex := &bricksindex.BricksIndex{BuiltInBricks: []bricksindex.Brick{{ID: "arduino:builtin"}}}

	t.Run("built-in and third-party bricks", func(t *testing.T) {
		resp, err := appbook.CreateApp(appbook.CreateAppRequest{
			Name: "with-bricks",
			Bricks: []app.Brick{
				{ID: "arduino:builtin"},
				{ID: "acme:camera"},
				{ID: "acme:audio", Version: "1.2.0"},
			},
		}, bricksIndex, idProvider, cfg)
		require.NoError(t, err)

		created, err := app.Load(resp.ID.ToPath())
		require.NoError(t, err)
		require.Equal(t, []app.Brick{
			{ID: "arduino:builtin"},
			{ID: "acme:camera"},
			{ID: "acme:audio", Version: "1.2.0"},
		}, created.Descriptor.Bricks)
	})

	for _, test := range []struct {
		name    string
		brick   app.Brick
		wantErr string
	}{
		{"a pinned built-in brick", app.Brick{ID: "arduino:builtin", Version: "1.0.0"}, "cannot be pinned to a version"},
		{"an invalid id", app.Brick{ID: "camera"}, `invalid brick id "camera"`},
		{"an invalid version", app.Brick{ID: "acme:camera", Version: "1.0.0+"}, `invalid version "1.0.0+"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "invalid-bricks", Bricks: []app.Brick{test.brick}}, bricksIndex, idProvider, cfg)
			require.ErrorIs(t, err, ErrBadRequest)
			require.ErrorIs(t, err, bricksindex.ErrInvalidAppBrick)
			require.ErrorContains(t, err, test.wantErr)
			require.NoDirExists(t, cfg.AppsDir().Join("invalid-bricks").String())
		})
	}
}

func TestCloneApp(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	originalAppID := f.Must(idProvider.ParseID("user:original-app"))
	originalAppPath := originalAppID.ToPath()
	r, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "original-app"}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.NoError(t, err)
	require.Equal(t, originalAppID, r.ID)
	require.DirExists(t, originalAppPath.String())

	t.Run("valid clone", func(t *testing.T) {
		t.Run("without name", func(t *testing.T) {
			resp, err := appbook.CloneApp(appbook.CloneAppRequest{FromID: originalAppID}, idProvider, cfg)
			require.NoError(t, err)
			require.Equal(t, f.Must(idProvider.ParseID("user:original-app-copy0")), resp.ID)
			appDir := cfg.AppsDir().Join("original-app-copy0")
			require.DirExists(t, appDir.String())
			t.Cleanup(func() {
				_ = appDir.RemoveAll()
			})

			srcFiles := f.Must(originalAppPath.ReadDir())
			srcFiles.Sort()
			dstFiles := f.Must(appDir.ReadDir())
			dstFiles.Sort()

			require.Len(t, srcFiles, len(dstFiles))

			for i, dstFile := range dstFiles {
				srcFile := srcFiles[i]
				require.Equal(t, srcFile.Base(), dstFile.Base())
				if srcFile.IsDir() {
					require.DirExists(t, dstFile.String())
					require.DirExists(t, srcFile.String())
				} else {
					srcFileContent := f.Must(srcFile.ReadFile())
					dstFileContent := f.Must(dstFile.ReadFile())
					require.Equal(t, dstFileContent, srcFileContent)
				}
			}
		})
		t.Run("with name", func(t *testing.T) {
			resp, err := appbook.CloneApp(appbook.CloneAppRequest{
				FromID: originalAppID,
				Name:   new("new-name"),
			}, idProvider, cfg)
			require.NoError(t, err)
			require.Equal(t, f.Must(idProvider.ParseID("user:new-name")), resp.ID)
			appDir := resp.ID.ToPath()
			require.DirExists(t, appDir.String())
			t.Cleanup(func() {
				_ = appDir.RemoveAll()
			})

			// The app.yaml will have the name set to the new-name
			clonedApp := f.Must(app.Load(appDir))
			require.Equal(t, "new-name", clonedApp.Name)
		})
		t.Run("with icon", func(t *testing.T) {
			resp, err := appbook.CloneApp(appbook.CloneAppRequest{
				FromID: originalAppID,
				Name:   new("with-icon"),
				Icon:   new("🦄"),
			}, idProvider, cfg)
			require.NoError(t, err)
			require.Equal(t, f.Must(idProvider.ParseID("user:with-icon")), resp.ID)
			appDir := resp.ID.ToPath()
			require.DirExists(t, appDir.String())
			t.Cleanup(func() {
				_ = appDir.RemoveAll()
			})

			// The app.yaml will have the icon set to 🦄
			clonedApp := f.Must(app.Load(appDir))
			require.Equal(t, "with-icon", clonedApp.Name)
			require.Equal(t, "🦄", clonedApp.Descriptor.Icon)
		})
		t.Run("skips .cache and data folder", func(t *testing.T) {
			baseApp := cfg.AppsDir().Join("app-with-cache")
			require.NoError(t, baseApp.Join(".cache").MkdirAll())
			require.NoError(t, baseApp.Join("data").MkdirAll())
			require.NoError(t, baseApp.Join("app.yaml").WriteFile([]byte("name: app-with-cache")))

			resp, err := appbook.CloneApp(appbook.CloneAppRequest{FromID: f.Must(idProvider.ParseID("user:app-with-cache"))}, idProvider, cfg)
			require.NoError(t, err)
			require.Equal(t, f.Must(idProvider.ParseID("user:app-with-cache-copy0")), resp.ID)
			appDir := resp.ID.ToPath()
			require.DirExists(t, appDir.String())
			require.NoDirExists(t, appDir.Join(".cache").String())
			require.NoDirExists(t, appDir.Join("data").String())

			t.Cleanup(func() {
				_ = appDir.RemoveAll()
				_ = baseApp.RemoveAll()
			})
		})
		t.Run("from a release", func(t *testing.T) {
			releaseDir := cfg.ReleasesDir().Join("a-release")
			t.Cleanup(func() { _ = releaseDir.RemoveAll() })
			require.NoError(t, releaseDir.Join("sketch").MkdirAll())
			require.NoError(t, releaseDir.Join("sketch", "sketch.ino").WriteFile([]byte("void setup() {}\nvoid loop() {}\n")))
			require.NoError(t, releaseDir.Join("sketch", "sketch.yaml").WriteFile([]byte("default_profile: default\n")))
			require.NoError(t, releaseDir.Join("python").MkdirAll())
			require.NoError(t, releaseDir.Join("python", "main.py").WriteFile([]byte("print('ready')\n")))
			require.NoError(t, releaseDir.Join(".cache").MkdirAll())
			require.NoError(t, releaseDir.Join(".cache", ReleaseFirmwareFileName).WriteFile([]byte("fw")))
			require.NoError(t, releaseDir.Join("data").MkdirAll())
			require.NoError(t, releaseDir.Join("app.yaml").WriteFile([]byte("name: a-release")))
			require.NoError(t, releaseDir.Join(app.ReleaseManifestFileName).WriteFile([]byte("schema: 1\nname: a-release\ntarget: unoq\n")))

			resp, err := appbook.CloneApp(appbook.CloneAppRequest{FromID: f.Must(idProvider.ParseID("release:a-release")), Name: new("from-release")}, idProvider, cfg)
			require.NoError(t, err)
			require.Equal(t, f.Must(idProvider.ParseID("user:from-release")), resp.ID)
			appDir := resp.ID.ToPath()
			t.Cleanup(func() { _ = appDir.RemoveAll() })

			require.FileExists(t, appDir.Join("sketch", "sketch.ino").String())
			require.FileExists(t, appDir.Join("sketch", "sketch.yaml").String())
			require.NoFileExists(t, appDir.Join(app.ReleaseManifestFileName).String())
			require.NoDirExists(t, appDir.Join(".cache").String())
			require.NoDirExists(t, appDir.Join("data").String())

			clonedApp, err := app.Load(appDir)
			require.NoError(t, err)
			require.False(t, clonedApp.IsRelease())
			_, err = clonedApp.GetAsEditable()
			require.NoError(t, err)
		})
	})

	t.Run("invalid app", func(t *testing.T) {
		t.Run("not existing origin", func(t *testing.T) {
			_, err := appbook.CloneApp(appbook.CloneAppRequest{FromID: f.Must(idProvider.ParseID("user:not-existing"))}, idProvider, cfg)
			require.ErrorIs(t, err, ErrAppDoesntExists)
		})
		t.Run("missing app yaml", func(t *testing.T) {
			err := cfg.AppsDir().Join("app-without-yaml").Mkdir()
			require.NoError(t, err)
			_, err = appbook.CloneApp(appbook.CloneAppRequest{FromID: f.Must(idProvider.ParseID("user:app-without-yaml"))}, idProvider, cfg)
			require.ErrorIs(t, err, app.ErrInvalidApp)
		})
		t.Run("name already exists", func(t *testing.T) {
			_, err = appbook.CloneApp(appbook.CloneAppRequest{
				FromID: originalAppID,
				Name:   new("original-app"),
			}, idProvider, cfg)
			require.ErrorIs(t, err, ErrAppAlreadyExists)
		})
	})
}

func TestEditApp(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)
	docker := newFakeDockerCli(t, nil)
	// The flow of the appbook router with Docker: the Docker check, then the edit.
	editApp := func(ctx context.Context, docker command.Cli, req appbook.AppEditRequest, a *app.ArduinoApp, cfg config.Configuration) error {
		if req.Name != nil {
			if err := CheckAppNotRunning(ctx, docker, *a); err != nil {
				return err
			}
		}
		return appbook.EditApp(req, a, cfg)
	}

	t.Run("with default", func(t *testing.T) {
		_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "app-default"}, &bricksindex.BricksIndex{}, idProvider, cfg)
		require.NoError(t, err)
		appDir := cfg.AppsDir().Join("app-default")

		t.Run("previously not default", func(t *testing.T) {
			app := f.Must(app.Load(appDir))

			previousDefaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.Nil(t, previousDefaultApp)

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Default: new(true)}, &app, cfg)
			require.NoError(t, err)

			currentDefaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.True(t, appDir.EquivalentTo(currentDefaultApp.FullPath))
		})
		t.Run("previously default", func(t *testing.T) {
			app := f.Must(app.Load(appDir))
			err := appbook.SetDefaultApp(&app, cfg)
			require.NoError(t, err)

			previousDefaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.True(t, appDir.EquivalentTo(previousDefaultApp.FullPath))

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Default: new(false)}, &app, cfg)
			require.NoError(t, err)

			currentDefaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.Nil(t, currentDefaultApp)
		})
	})

	t.Run("with name", func(t *testing.T) {
		originalAppName := "original-name"
		_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: originalAppName}, &bricksindex.BricksIndex{}, idProvider, cfg)
		require.NoError(t, err)
		appDir := cfg.AppsDir().Join(originalAppName)
		userApp := f.Must(app.Load(appDir))
		originalPath := userApp.FullPath

		err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("new-name")}, &userApp, cfg)
		require.NoError(t, err)
		editedApp, err := app.Load(cfg.AppsDir().Join("new-name"))
		require.NoError(t, err)
		require.Equal(t, "new-name", editedApp.Name)
		require.True(t, originalPath.NotExist()) // The original app directory should be removed after renaming

		t.Run("already existing name", func(t *testing.T) {
			existingAppName := "existing-name"
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: existingAppName}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			appDir := cfg.AppsDir().Join(existingAppName)
			existingApp := f.Must(app.Load(appDir))

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("new-name")}, &existingApp, cfg)
			require.NoError(t, err)
			require.Equal(t, cfg.AppsDir().Join("new-name-1").String(), existingApp.FullPath.String())
			require.True(t, appDir.NotExist())
			editedApp, err := app.Load(cfg.AppsDir().Join("new-name-1"))
			require.NoError(t, err)
			require.Equal(t, "new-name", editedApp.Name)

			// The app already sits in the first free suffixed folder: it stays there.
			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("New-Name")}, &existingApp, cfg)
			require.NoError(t, err)
			require.Equal(t, cfg.AppsDir().Join("new-name-1").String(), existingApp.FullPath.String())
		})

		t.Run("name with an empty slug", func(t *testing.T) {
			appName := "empty-slug"
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: appName}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			appDir := cfg.AppsDir().Join(appName)
			emptySlugApp := f.Must(app.Load(appDir))

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("$$$"), Default: new(true)}, &emptySlugApp, cfg)
			require.ErrorIs(t, err, app.ErrInvalidApp)
			defaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.Nil(t, defaultApp) // A rejected edit must not set the default app
			require.Equal(t, appDir.String(), emptySlugApp.FullPath.String())
			require.True(t, cfg.AppsDir().Join("-1").NotExist())
			editedApp, err := app.Load(appDir)
			require.NoError(t, err)
			require.Equal(t, appName, editedApp.Name)
		})

		t.Run("same slug as the current folder", func(t *testing.T) {
			appName := "same-slug"
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: appName}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			appDir := cfg.AppsDir().Join(appName)
			sameSlugApp := f.Must(app.Load(appDir))

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("Same-Slug")}, &sameSlugApp, cfg)
			require.NoError(t, err)
			require.Equal(t, appDir.String(), sameSlugApp.FullPath.String())
			editedApp, err := app.Load(appDir)
			require.NoError(t, err)
			require.Equal(t, "Same-Slug", editedApp.Name)
		})

		t.Run("running app", func(t *testing.T) {
			appName := "running-app"
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: appName}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			appDir := cfg.AppsDir().Join(appName)
			runningApp := f.Must(app.Load(appDir))
			runningDocker := newFakeDockerCli(t, []container.Summary{{
				Labels: map[string]string{DockerAppPathLabel: appDir.String()},
				State:  container.StateRunning,
				Status: "Up 5 minutes",
			}})

			err = editApp(t.Context(), runningDocker, appbook.AppEditRequest{Name: new("running-renamed")}, &runningApp, cfg)
			require.ErrorIs(t, err, ErrAppRunning)
			require.True(t, appDir.Exist())
			require.True(t, cfg.AppsDir().Join("running-renamed").NotExist())

			// Only the rename is refused: other fields can still be edited.
			err = editApp(t.Context(), runningDocker, appbook.AppEditRequest{Description: new("new desc")}, &runningApp, cfg)
			require.NoError(t, err)
		})

		t.Run("renaming the default app keeps it default", func(t *testing.T) {
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "default-to-rename"}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			defaultApp := f.Must(app.Load(cfg.AppsDir().Join("default-to-rename")))
			_, err = appbook.CreateApp(appbook.CreateAppRequest{Name: "other-to-rename"}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			otherApp := f.Must(app.Load(cfg.AppsDir().Join("other-to-rename")))
			require.NoError(t, appbook.SetDefaultApp(&defaultApp, cfg))
			t.Cleanup(func() { _ = appbook.SetDefaultApp(nil, cfg) })

			// Renaming another app leaves the default app untouched.
			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("other-renamed")}, &otherApp, cfg)
			require.NoError(t, err)
			currentDefaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.NotNil(t, currentDefaultApp)
			require.True(t, cfg.AppsDir().Join("default-to-rename").EqualsTo(currentDefaultApp.FullPath))

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("default-renamed")}, &defaultApp, cfg)
			require.NoError(t, err)
			currentDefaultApp, err = appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.NotNil(t, currentDefaultApp)
			require.True(t, cfg.AppsDir().Join("default-renamed").EqualsTo(currentDefaultApp.FullPath))
		})

		t.Run("default and name in the same request", func(t *testing.T) {
			_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: "set-and-rename"}, &bricksindex.BricksIndex{}, idProvider, cfg)
			require.NoError(t, err)
			userApp := f.Must(app.Load(cfg.AppsDir().Join("set-and-rename")))
			t.Cleanup(func() { _ = appbook.SetDefaultApp(nil, cfg) })

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("set-and-renamed"), Default: new(true)}, &userApp, cfg)
			require.NoError(t, err)
			currentDefaultApp, err := appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.NotNil(t, currentDefaultApp)
			require.True(t, cfg.AppsDir().Join("set-and-renamed").EqualsTo(currentDefaultApp.FullPath))

			err = editApp(t.Context(), docker, appbook.AppEditRequest{Name: new("unset-and-renamed"), Default: new(false)}, &userApp, cfg)
			require.NoError(t, err)
			currentDefaultApp, err = appbook.GetDefaultApp(cfg)
			require.NoError(t, err)
			require.Nil(t, currentDefaultApp)
		})
	})

	t.Run("with icon and description", func(t *testing.T) {
		commonAppName := "common-app"
		_, err := appbook.CreateApp(appbook.CreateAppRequest{Name: commonAppName}, &bricksindex.BricksIndex{}, idProvider, cfg)
		require.NoError(t, err)
		commonAppDir := cfg.AppsDir().Join(commonAppName)
		commonApp := f.Must(app.Load(commonAppDir))

		err = editApp(t.Context(), docker, appbook.AppEditRequest{
			Icon:        new("💻"),
			Description: new("new desc"),
		}, &commonApp, cfg)
		require.NoError(t, err)
		editedApp := f.Must(app.Load(commonAppDir))
		require.Equal(t, "new desc", editedApp.Descriptor.Description)
		require.Equal(t, "💻", editedApp.Descriptor.Icon)
	})
}

func TestListApp(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	docker, err := dockerClient.New(dockerClient.FromEnv)
	require.NoError(t, err)
	dockerCli, err := command.NewDockerCli(
		command.WithAPIClient(docker),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)

	err = dockerCli.Initialize(&flags.ClientOptions{})
	require.NoError(t, err)

	createApp(t, "app1", false, idProvider, cfg)
	createApp(t, "app2", false, idProvider, cfg)
	createApp(t, "example1", true, idProvider, cfg)

	t.Run("release metadata", func(t *testing.T) {
		createdAt := time.Date(2026, 9, 14, 13, 45, 12, 0, time.UTC)
		for _, name := range []string{"dated-release", "old-release"} {
			releaseDir := cfg.ReleasesDir().Join(name)
			require.NoError(t, releaseDir.MkdirAll())
			require.NoError(t, releaseDir.Join("app.yaml").WriteFile([]byte("name: "+name+"\n")))
			require.NoError(t, releaseDir.Join("python").MkdirAll())
			require.NoError(t, releaseDir.Join("python", "main.py").WriteFile([]byte("print('ready')\n")))
			if name == "dated-release" {
				require.NoError(t, writeReleaseManifest(releaseDir, ReleaseManifest{
					Schema: app.ReleaseManifestSchema, Name: name, Target: "unoq", CreatedAt: createdAt, ReleaseLabel: "v1.0",
				}))
			} else {
				require.NoError(t, releaseDir.Join(app.ReleaseManifestFileName).WriteFile([]byte("schema: 1\nname: old-release\ntarget: unoq\n")))
			}
		}

		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{ShowApps: true, ShowReleases: true}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Empty(t, res.BrokenApps)
		require.Len(t, res.Apps, 4)
		for _, info := range res.Apps {
			encoded, err := json.Marshal(info)
			require.NoError(t, err)
			if info.Name == "dated-release" {
				require.Equal(t, &createdAt, info.CreatedAt)
				assert.Equal(t, "v1.0", info.ReleaseLabel)
				assert.Contains(t, string(encoded), `"created_at":"2026-09-14T13:45:12Z"`)
				assert.Contains(t, string(encoded), `"release_label":"v1.0"`)
			} else {
				assert.Nil(t, info.CreatedAt)
				assert.Empty(t, info.ReleaseLabel)
				assert.NotContains(t, string(encoded), `"created_at"`)
				assert.NotContains(t, string(encoded), `"release_label"`)
			}
		}
	})

	t.Run("list all apps", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps:     true,
			ShowExamples: true,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)
		assert.Empty(t, res.BrokenApps)
		assert.Empty(t, gCmp.Diff([]appbook.AppInfo{
			{
				ID:          f.Must(idProvider.ParseID("examples:inspirational/example1")),
				Name:        "example1",
				Description: "",
				Icon:        "😃",
				Status:      "uninitialized",
				Example:     true,
				Default:     false,
			},
			{
				ID:          f.Must(idProvider.ParseID("user:app1")),
				Name:        "app1",
				Description: "",
				Icon:        "😃",
				Status:      "uninitialized",
				Example:     false,
				Default:     false,
			},
			{
				ID:          f.Must(idProvider.ParseID("user:app2")),
				Name:        "app2",
				Description: "",
				Icon:        "😃",
				Status:      "uninitialized",
				Example:     false,
				Default:     false,
			},
		}, res.Apps))
	})

	t.Run("list only apps", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps:     true,
			ShowExamples: false,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)
		assert.Empty(t, res.BrokenApps)
		assert.Empty(t, gCmp.Diff([]appbook.AppInfo{
			{
				ID:          f.Must(idProvider.ParseID("user:app1")),
				Name:        "app1",
				Description: "",
				Icon:        "😃",
				Status:      "uninitialized",
				Example:     false,
				Default:     false,
			},
			{
				ID:          f.Must(idProvider.ParseID("user:app2")),
				Name:        "app2",
				Description: "",
				Icon:        "😃",
				Status:      "uninitialized",
				Example:     false,
				Default:     false,
			},
		}, res.Apps))
	})

	t.Run("list only examples", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps:     false,
			ShowExamples: true,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)
		assert.Empty(t, res.BrokenApps)
		assert.Empty(t, gCmp.Diff([]appbook.AppInfo{
			{
				ID:          f.Must(idProvider.ParseID("examples:inspirational/example1")),
				Name:        "example1",
				Description: "",
				Icon:        "😃",
				Status:      "uninitialized",
				Example:     true,
				Default:     false,
			},
		}, res.Apps))
	})

	t.Run("ignore temporary apps starting with .tmp_", func(t *testing.T) {
		tmpAppDir, cleanup, err := app.MkTmpAppDir(cfg.AppsDir(), "tmp-app")
		require.NoError(t, err)
		defer cleanup()
		tmpAppPath := tmpAppDir.Parent()

		tmpAppName := tmpAppPath.Base()
		require.True(t, strings.HasPrefix(tmpAppName, ".tmp_"))

		_, err = os.Create(tmpAppPath.Join("app.yaml").String())
		require.NoError(t, err)

		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps: true,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)

		for _, a := range res.Apps {
			assert.NotEqual(t, tmpAppName, a.Name, ".temp_ app should be ignored")

			if strings.Contains(a.ID.String(), tmpAppName) {
				t.Errorf("the app %s was not filtered out", a.Name)
			}
		}

		// check on broken apps
		for _, b := range res.BrokenApps {
			assert.NotContains(t, b.Name, tmpAppName, "the temporary app should not be in the broken apps list")
		}
	})

	t.Run("ignore apps staged inside a .tmp_ container", func(t *testing.T) {
		stagedAppPath, cleanup, err := app.MkTmpAppDir(cfg.AppsDir(), "staged-app")
		require.NoError(t, err)
		defer cleanup()
		containerPath := stagedAppPath.Parent()
		require.NoError(t, stagedAppPath.Join("app.yaml").WriteFile([]byte("name: staged-app")))

		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps: true,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)

		for _, a := range res.Apps {
			assert.NotContains(t, a.ID.String(), containerPath.Base(), "the staged app should not be listed")
		}
		for _, b := range res.BrokenApps {
			assert.NotContains(t, b.Name, "staged-app", "the staged app should not be in the broken apps list")
		}
	})

	t.Run("ignore releases staged by an install", func(t *testing.T) {
		stagingDir, cleanup, err := app.MkTmpAppDir(cfg.ReleasesDir(), "staged-release")
		require.NoError(t, err)
		defer cleanup()
		containerPath := stagingDir.Parent()
		require.True(t, strings.HasPrefix(containerPath.Base(), ".tmp_"))
		require.True(t, app.IsValidFolderName(stagingDir.Base()), "the staged release must be loadable")
		require.NoError(t, stagingDir.Join("app.yaml").WriteFile([]byte("name: staged-release")))
		require.NoError(t, stagingDir.Join("python").MkdirAll())
		require.NoError(t, stagingDir.Join("python", "main.py").WriteFile([]byte("print('hi')\n")))

		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps:     true,
			ShowReleases: true,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)

		for _, a := range res.Apps {
			assert.NotContains(t, a.ID.String(), containerPath.Base(), "the staged release should not be listed")
		}
		for _, b := range res.BrokenApps {
			assert.NotContains(t, b.Name, "staged-release", "the staged release should not be in the broken apps list")
		}
	})

	t.Run("test nested apps do not produce bogus broken apps in parent dirs", func(t *testing.T) {
		// https://github.com/arduino/arduino-app-cli/issues/220

		createApp(t, "inside", false, idProvider, cfg)
		outsideAppDir := cfg.AppsDir().Join("inside")
		t.Cleanup(func() { _ = outsideAppDir.RemoveAll() })

		nestedAppDir := cfg.AppsDir().Join("nested")
		require.NoError(t, cfg.AppsDir().Join("nested").Mkdir())
		t.Cleanup(func() { _ = nestedAppDir.RemoveAll() })
		require.NoError(t, outsideAppDir.Rename(nestedAppDir.Join("inside")))

		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{
			ShowApps: true,
		}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Empty(t, res.BrokenApps)
	})
}

func TestListAppsFiltersByBricksIndex(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	docker, err := dockerClient.New(dockerClient.FromEnv)
	require.NoError(t, err)
	dockerCli, err := command.NewDockerCli(
		command.WithAPIClient(docker),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)
	err = dockerCli.Initialize(&flags.ClientOptions{})
	require.NoError(t, err)

	// Create a compatible example (uses arduino:compatible_brick)
	compatibleExID := createApp(t, "compatible-example", true, idProvider, cfg)
	compatibleEx, err := app.Load(compatibleExID.ToPath())
	require.NoError(t, err)
	compatibleEx.Descriptor.Bricks = []app.Brick{{ID: "arduino:compatible_brick"}}
	require.NoError(t, mustEdit(t, &compatibleEx).Save())

	// Create an incompatible example (uses arduino:incompatible_brick, absent from the index)
	incompatibleExID := createApp(t, "incompatible-example", true, idProvider, cfg)
	incompatibleEx, err := app.Load(incompatibleExID.ToPath())
	require.NoError(t, err)
	incompatibleEx.Descriptor.Bricks = []app.Brick{{ID: "arduino:incompatible_brick"}}
	require.NoError(t, mustEdit(t, &incompatibleEx).Save())

	// Create a user app with the incompatible brick — should never be filtered
	userAppID := createApp(t, "user-app", false, idProvider, cfg)
	userApp, err := app.Load(userAppID.ToPath())
	require.NoError(t, err)
	userApp.Descriptor.Bricks = []app.Brick{{ID: "arduino:incompatible_brick"}}
	require.NoError(t, mustEdit(t, &userApp).Save())

	// Build a bricks index that only contains arduino:compatible_brick
	bricksIndexContent := []byte(`
bricks:
- id: arduino:compatible_brick
  name: Compatible Brick
  description: A brick compatible with the selected board
`)
	require.NoError(t, cfg.AssetDir().MkdirAll())
	require.NoError(t, cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent))
	idx, err := bricksindex.Load(platform.GetPlatform(nil), cfg.AssetDir())
	require.NoError(t, err)

	t.Run("compatible example is listed", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{ShowExamples: true}, idProvider, idx, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Len(t, res.Apps, 1)
		assert.Equal(t, compatibleExID, res.Apps[0].ID)
	})

	t.Run("incompatible example is excluded", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{ShowExamples: true}, idProvider, idx, cfg, unoQPlatform)
		require.NoError(t, err)
		for _, a := range res.Apps {
			assert.NotEqual(t, incompatibleExID, a.ID, "incompatible example should be filtered out")
		}
	})

	t.Run("user app with incompatible brick is still listed", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{ShowApps: true}, idProvider, idx, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Len(t, res.Apps, 1)
		assert.Equal(t, userAppID, res.Apps[0].ID)
	})

	t.Run("nil bricks index disables filtering", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{ShowExamples: true}, idProvider, nil, cfg, unoQPlatform)
		require.NoError(t, err)
		assert.Len(t, res.Apps, 2)
	})
}

func TestListAppsLocalBricksCompatibility(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	docker, err := dockerClient.New(dockerClient.FromEnv)
	require.NoError(t, err)
	dockerCli, err := command.NewDockerCli(
		command.WithAPIClient(docker),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)
	err = dockerCli.Initialize(&flags.ClientOptions{})
	require.NoError(t, err)

	// Create an example that references a local brick not in the built-in index
	exampleID := createApp(t, "local-brick-example", true, idProvider, cfg)
	exampleApp, err := app.Load(exampleID.ToPath())
	require.NoError(t, err)
	exampleApp.Descriptor.Bricks = []app.Brick{{ID: "local:my_custom_brick"}}
	require.NoError(t, mustEdit(t, &exampleApp).Save())

	// Add a local brick to the app's bricks/ folder
	localBrickDir := exampleID.ToPath().Join("bricks", "local", "my_custom_brick")
	require.NoError(t, localBrickDir.MkdirAll())
	localBrickConfig := []byte("id: local:my_custom_brick\nname: My Custom Brick\ndescription: A local brick\n")
	require.NoError(t, localBrickDir.Join("brick_config.yaml").WriteFile(localBrickConfig))

	// Build a bricks index with no built-in bricks (empty)
	bricksIndexContent := []byte("bricks: []\n")
	require.NoError(t, cfg.AssetDir().MkdirAll())
	require.NoError(t, cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent))
	idx, err := bricksindex.Load(platform.GetPlatform(nil), cfg.AssetDir())
	require.NoError(t, err)

	t.Run("example with only local bricks is listed even when index is empty", func(t *testing.T) {
		res, err := ListApps(t.Context(), dockerCli, appbook.ListAppRequest{ShowExamples: true}, idProvider, idx, cfg, unoQPlatform)
		require.NoError(t, err)
		require.Len(t, res.Apps, 1)
		assert.Equal(t, exampleID, res.Apps[0].ID)
	})
}

// fakeContainerClient is a client.APIClient that only implements ContainerList.
// All other APIClient methods panic and must not be called.
type fakeContainerClient struct {
	dockerClient.APIClient

	containers []container.Summary
	err        error
}

func (f *fakeContainerClient) ContainerList(_ context.Context, _ dockerClient.ContainerListOptions) (dockerClient.ContainerListResult, error) {
	if f.err != nil {
		return dockerClient.ContainerListResult{}, f.err
	}
	return dockerClient.ContainerListResult{Items: f.containers}, nil
}

// Ping reports the daemon as unreachable so that the DockerCli initialization
// does not try to negotiate the API version with this fake client.
func (f *fakeContainerClient) Ping(_ context.Context, _ dockerClient.PingOptions) (dockerClient.PingResult, error) {
	return dockerClient.PingResult{}, errors.New("docker daemon not reachable")
}

func newFakeDockerCli(t *testing.T, containers []container.Summary) command.Cli {
	cli, err := command.NewDockerCli(
		command.WithAPIClient(&fakeContainerClient{containers: containers}),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)
	require.NoError(t, cli.Initialize(&flags.ClientOptions{}))
	return cli
}

func TestListActiveApps(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	app1ID := createApp(t, "app1", false, idProvider, cfg)
	app2ID := createApp(t, "app2", false, idProvider, cfg)
	exampleID := createApp(t, "example1", true, idProvider, cfg)

	newDockerCli := func(containers []container.Summary) command.Cli {
		return newFakeDockerCli(t, containers)
	}

	containerFor := func(appPath *paths.Path, state container.ContainerState, status string) container.Summary {
		return container.Summary{
			Labels: map[string]string{
				DockerAppPathLabel: appPath.String(),
				DockerAppMainLabel: "true",
			},
			State:  state,
			Status: status,
		}
	}

	t.Run("running and stopped apps are returned with their status, sorted by path", func(t *testing.T) {
		cli := newDockerCli([]container.Summary{
			containerFor(app2ID.ToPath(), container.StateExited, "Exited (137)"),
			containerFor(app1ID.ToPath(), container.StateRunning, "Up 5 minutes"),
		})

		apps, err := ListActiveApps(t.Context(), cli, idProvider)
		require.NoError(t, err)
		assert.Empty(t, gCmp.Diff([]appbook.AppInfo{
			{
				ID:          app1ID,
				Name:        "app1",
				Description: "",
				Icon:        "😃",
				Status:      StatusRunning,
				Example:     false,
				Default:     false,
			},
			{
				ID:          app2ID,
				Name:        "app2",
				Description: "",
				Icon:        "😃",
				Status:      StatusStopped,
				Example:     false,
				Default:     false,
			},
		}, apps))
	})

	t.Run("example apps are returned with the example id", func(t *testing.T) {
		cli := newDockerCli([]container.Summary{
			containerFor(exampleID.ToPath(), container.StateRunning, "Up 5 minutes"),
		})

		apps, err := ListActiveApps(t.Context(), cli, idProvider)
		require.NoError(t, err)
		require.Len(t, apps, 1)
		assert.Empty(t, gCmp.Diff(appbook.AppInfo{
			ID:          exampleID,
			Name:        "example1",
			Description: "",
			Icon:        "😃",
			Status:      StatusRunning,
			Example:     true,
			Default:     false,
		}, apps[0]))
	})

	t.Run("apps in unknown locations are included", func(t *testing.T) {
		unknownAppPath := paths.New(t.TempDir()).Join("my-app")
		require.NoError(t, unknownAppPath.MkdirAll())
		require.NoError(t, unknownAppPath.Join("app.yaml").WriteFile([]byte("name: My App\n")))
		require.NoError(t, unknownAppPath.Join("python").MkdirAll())
		require.NoError(t, unknownAppPath.Join("python", "main.py").WriteFile([]byte("print('running')\n")))

		cli := newDockerCli([]container.Summary{
			containerFor(unknownAppPath, container.StateRunning, "Up 5 minutes"),
		})

		apps, err := ListActiveApps(t.Context(), cli, idProvider)
		require.NoError(t, err)
		require.Len(t, apps, 1)
		assert.Empty(t, gCmp.Diff(appbook.AppInfo{
			ID:          f.Must(idProvider.IDFromPath(unknownAppPath)),
			Name:        "My App",
			Description: "",
			Icon:        "",
			Status:      StatusRunning,
			Example:     false,
			Default:     false,
		}, apps[0]))
	})

	t.Run("apps with broken metadata are still shown with the path name", func(t *testing.T) {
		brokenAppPath := cfg.AppsDir().Join("broken-app")
		require.NoError(t, brokenAppPath.MkdirAll())
		require.NoError(t, brokenAppPath.Join("app.yaml").WriteFile([]byte("not: [valid: yaml\n")))
		t.Cleanup(func() { _ = brokenAppPath.RemoveAll() })

		cli := newDockerCli([]container.Summary{
			containerFor(brokenAppPath, container.StateRunning, "Up 5 minutes"),
		})

		apps, err := ListActiveApps(t.Context(), cli, idProvider)
		require.NoError(t, err)
		require.Len(t, apps, 1)
		assert.Empty(t, gCmp.Diff(appbook.AppInfo{
			ID:          f.Must(idProvider.ParseID("user:broken-app")),
			Name:        "broken-app",
			Description: "",
			Icon:        "",
			Status:      StatusRunning,
			Example:     false,
			Default:     false,
		}, apps[0]))
	})

	t.Run("apps whose directory is missing are still shown with the id and the path name", func(t *testing.T) {
		goneAppPath := cfg.AppsDir().Join("gone-app")

		cli := newDockerCli([]container.Summary{
			containerFor(goneAppPath, container.StateRunning, "Up 5 minutes"),
		})

		apps, err := ListActiveApps(t.Context(), cli, idProvider)
		require.NoError(t, err)
		require.Len(t, apps, 1)
		// The app directory does not exist: the ID is computed from the Docker label
		// path and only the path name is available as fallback for the name.
		assert.Empty(t, gCmp.Diff(appbook.AppInfo{
			ID:     f.Must(idProvider.ParseID("user:gone-app")),
			Name:   "gone-app",
			Status: StatusRunning,
		}, apps[0]))
	})

	t.Run("returns an error if the docker status cannot be retrieved", func(t *testing.T) {
		cli, err := command.NewDockerCli(
			command.WithAPIClient(&fakeContainerClient{err: errors.New("cannot connect to docker")}),
			command.WithBaseContext(t.Context()),
		)
		require.NoError(t, err)
		require.NoError(t, cli.Initialize(&flags.ClientOptions{}))

		_, err = ListActiveApps(t.Context(), cli, idProvider)
		require.ErrorContains(t, err, "failed to list apps status")
	})
}

func setTestOrchestratorConfig(t *testing.T) config.Configuration {
	t.Helper()

	tmpDir := paths.New(t.TempDir())
	t.Setenv("ARDUINO_APP_CLI__APPS_DIR", tmpDir.Join("apps").String())
	t.Setenv("ARDUINO_APP_CLI__CONFIG_DIR", tmpDir.Join("config").String())
	t.Setenv("ARDUINO_APP_CLI__DATA_DIR", tmpDir.Join("data").String())
	cfg, err := config.NewFromEnv()
	require.NoError(t, err)

	// Simulate what the deb postinst does in production: pre-create the data
	// dirs that would otherwise be shipped and chowned by the package
	// (AssetDir and the common examples dir).
	require.NoError(t, cfg.AssetDir().MkdirAll())
	require.NoError(t, cfg.ExamplesDirs(platform.Platform{})[0].MkdirAll())

	return cfg
}

func createApp(
	t *testing.T,
	name string,
	isExample bool,
	idProvider *appid.Provider,
	cfg config.Configuration,
) appid.ID {
	t.Helper()

	res, err := appbook.CreateApp(appbook.CreateAppRequest{
		Name: name,
		Icon: "😃",
	}, &bricksindex.BricksIndex{}, idProvider, cfg)
	require.NoError(t, err)
	require.Empty(t, gCmp.Diff(f.Must(idProvider.ParseID("user:"+name)), res.ID))
	if isExample {
		newPath := cfg.ExamplesDirs(platform.Platform{})[0].Join(name)
		err = os.Rename(res.ID.ToPath().String(), newPath.String())
		require.NoError(t, err)
		newID, err := idProvider.IDFromPath(newPath)
		require.NoError(t, err)
		assert.Empty(t, gCmp.Diff(f.Must(idProvider.ParseID("examples:inspirational/"+name)), newID))
		res.ID = newID
	}

	return res.ID
}

func TestGetAppEnvironmentVariablesWithDefaults(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	docker, err := dockerClient.New(dockerClient.FromEnv)
	require.NoError(t, err)
	dockerCli, err := command.NewDockerCli(
		command.WithAPIClient(docker),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)

	err = dockerCli.Initialize(&flags.ClientOptions{})
	require.NoError(t, err)

	appId := createApp(t, "app1", false, idProvider, cfg)
	appDesc, err := app.Load(appId.ToPath())
	require.NoError(t, err)
	appDesc.Descriptor.Bricks = []app.Brick{
		{
			ID:        "arduino:object_detection",
			Model:     "",                                        // use the default model
			Variables: map[string]string{"PASSWORD": "pa$sword"}, // PASSWORD is not declared, the declared ones use their default
		},
	}

	bricksIndexContent := []byte(`
bricks:
- id: arduino:object_detection
  name: Object Detection
  description: "Brick for object detection using a pre-trained model. It processes\
    \ images and returns the predicted class label, bounding-boxes and confidence\
    \ score.\nBrick is designed to work with pre-trained models provided by framework\
    \ or with custom object detection models trained on Edge Impulse platform. \n"
  ports: []
  category: video
  model_name: yolox-object-detection
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/models
    description: path to the custom model directory
  - name: EI_OBJ_DETECTION_MODEL
    default_value: /models/ootb/ei/yolo-x-nano.eim
    description: path to the model file
`)
	err = cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)
	bricksIndex, err := bricksindex.Load(platform.GetPlatform(nil), cfg.AssetDir())
	assert.NoError(t, err)

	modelsIndexContent := []byte(`
models:
- yolox-object-detection:
    runner: brick
    name : "General purpose object detection - YoloX"
    description: "General purpose object detection model based on YoloX Nano. This model is trained on the COCO dataset and can detect 80 different object classes."
    metadata:
      source: "edgeimpulse"
      ei-project-id: 717280
      source-model-id: "YOLOX-Nano"
      source-model-url: "https://github.com/Megvii-BaseDetection/YOLOX"
    bricks:
    - id: arduino:object_detection
    - id: arduino:video_object_detection
`)
	err = cfg.AssetDir().Join("models-list.yaml").WriteFile(modelsIndexContent)
	require.NoError(t, err)
	modelIndex, err := modelsindex.Load(platform.GetPlatform(nil), cfg.AssetDir(), cfg.ModelsDir(), cfg.CustomModelsDir(), nil, config.Configuration{})
	require.NoError(t, err)

	env := hostEnvironment(t.Context(), appDesc.FullPath, cfg).Merge(appEnvironment(t.Context(), appDesc, bricksIndex, modelIndex, platform.Platform{}))
	require.Equal(t, cfg.AppsDir().Join("app1").String(), env["APP_HOME"])
	require.Equal(t, cfg.ModelsDir().String(), env["MODELS_PATH"])
	require.Equal(t, "/models/ootb/ei/yolo-x-nano.eim", env["EI_OBJ_DETECTION_MODEL"])
	require.Equal(t, "/home/arduino/.arduino-bricks/models", env["CUSTOM_MODEL_PATH"])
	require.Equal(t, "pa$$sword", env["PASSWORD"], "a $ of the app is escaped for compose")
	// we ignore HOST_IP since it's dynamic
}

func TestGetAppEnvironmentVariablesWithCustomModelOverrides(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	docker, err := dockerClient.New(dockerClient.FromEnv)
	require.NoError(t, err)
	dockerCli, err := command.NewDockerCli(
		command.WithAPIClient(docker),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)

	err = dockerCli.Initialize(&flags.ClientOptions{})
	require.NoError(t, err)

	appId := createApp(t, "app1", false, idProvider, cfg)
	appDesc, err := app.Load(appId.ToPath())
	require.NoError(t, err)
	appDesc.Descriptor.Bricks = []app.Brick{
		{
			ID: "arduino:object_detection",
			Variables: map[string]string{
				"EI_OBJ_DETECTION_MODEL": "/home/arduino/.arduino-bricks/models/face-det.eim",
			}, // override the default model via ENV variable
		},
	}

	bricksIndexContent := []byte(`
bricks:
- id: arduino:object_detection
  name: Object Detection
  description: "Brick for object detection using a pre-trained model. It processes\
    \ images and returns the predicted class label, bounding-boxes and confidence\
    \ score.\nBrick is designed to work with pre-trained models provided by framework\
    \ or with custom object detection models trained on Edge Impulse platform. \n"
  category: video
  model_name: yolox-object-detection
  variables:
  - name: CUSTOM_MODEL_PATH
    default_value: /home/arduino/.arduino-bricks/models
    description: path to the custom model directory
  - name: EI_OBJ_DETECTION_MODEL
    default_value: /models/ootb/ei/yolo-x-nano.eim
    description: path to the model file
`)
	err = cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)
	bricksIndex, err := bricksindex.Load(platform.GetPlatform(nil), cfg.AssetDir())
	assert.NoError(t, err)

	modelsIndexContent := []byte(`
models:
- yolox-object-detection:
    runner: brick
    name : "General purpose object detection - YoloX"
    description: "General purpose object detection model based on YoloX Nano. This model is trained on the COCO dataset and can detect 80 different object classes."
    metadata:
      source: "edgeimpulse"
      ei-project-id: 717280
      source-model-id: "YOLOX-Nano"
      source-model-url: "https://github.com/Megvii-BaseDetection/YOLOX"
    bricks:
    - id: arduino:object_detection
    - id: arduino:video_object_detection
`)
	err = cfg.AssetDir().Join("models-list.yaml").WriteFile(modelsIndexContent)
	require.NoError(t, err)
	modelIndex, err := modelsindex.Load(platform.GetPlatform(nil), cfg.AssetDir(), cfg.ModelsDir(), cfg.CustomModelsDir(), nil, config.Configuration{})
	require.NoError(t, err)

	env := hostEnvironment(t.Context(), appDesc.FullPath, cfg).Merge(appEnvironment(t.Context(), appDesc, bricksIndex, modelIndex, platform.Platform{}))
	require.Equal(t, cfg.AppsDir().Join("app1").String(), env["APP_HOME"])
	require.Equal(t, "/home/arduino/.arduino-bricks/models/face-det.eim", env["EI_OBJ_DETECTION_MODEL"])
	require.Equal(t, "/home/arduino/.arduino-bricks/models", env["CUSTOM_MODEL_PATH"])
	// we ignore HOST_IP since it's dynamic
}

func TestGetAppEnvironmentVariablesUsingMultipleBricks(t *testing.T) {
	cfg := setTestOrchestratorConfig(t)
	idProvider := appid.NewAppProvider(cfg, unoQPlatform)

	docker, err := dockerClient.New(dockerClient.FromEnv)
	require.NoError(t, err)
	dockerCli, err := command.NewDockerCli(
		command.WithAPIClient(docker),
		command.WithBaseContext(t.Context()),
	)
	require.NoError(t, err)

	err = dockerCli.Initialize(&flags.ClientOptions{})
	require.NoError(t, err)

	appId := createApp(t, "app1", false, idProvider, cfg)
	appDesc, err := app.Load(appId.ToPath())
	require.NoError(t, err)
	appDesc.Descriptor.Bricks = []app.Brick{
		{ID: "arduino:object_detection", Model: "a-model-compatible-with-multiple-bricks"},
		{ID: "arduino:video_object_detection", Model: "a-model-compatible-with-multiple-bricks"},
	}

	bricksIndexContent := []byte(`
bricks:
  - id: arduino:object_detection
    model_name: a-model-compatible-with-multiple-bricks
    variables:
      - name: EI_OBJ_DETECTION_MODEL
        description: Path to the model file
        hidden: true
        default_value: /default/path/obj.eim
      - name: COMMON_ENV
        description: a common env variable between bricks
        default_value: "default-common-video"

  - id: arduino:video_object_detection
    model_name: a-model-compatible-with-multiple-bricks
    variables:
      - name: EI_V_OBJ_DETECTION_MODEL
        description: Path to the model file
        hidden: true
        default_value: /default/path/video.eim
      - name: COMMON_ENV
        description: a common env variable between bricks
        default_value: "default-common-obj"
      - name: MY_VIDEO_ENV
        description: Video device path
        hidden: true
        default_value: /default/video/value

  `)
	err = cfg.AssetDir().Join("bricks-list.yaml").WriteFile(bricksIndexContent)
	require.NoError(t, err)
	bricksIndex, err := bricksindex.Load(platform.GetPlatform(nil), cfg.AssetDir())
	assert.NoError(t, err)

	modelsIndexContent := []byte(`
models:
  - a-model-compatible-with-multiple-bricks:
      bricks:
        - id: arduino:object_detection
          model_configuration:
            EI_OBJ_DETECTION_MODEL: "/models/path/obj.eim"
        - id: arduino:video_object_detection
          model_configuration:
            EI_V_OBJ_DETECTION_MODEL: "/models/path/video.eim"
`)
	err = cfg.AssetDir().Join("models-list.yaml").WriteFile(modelsIndexContent)
	require.NoError(t, err)
	modelIndex, err := modelsindex.Load(platform.GetPlatform(nil), cfg.AssetDir(), cfg.ModelsDir(), cfg.CustomModelsDir(), nil, config.Configuration{})
	require.NoError(t, err)

	env := hostEnvironment(t.Context(), appDesc.FullPath, cfg).Merge(appEnvironment(t.Context(), appDesc, bricksIndex, modelIndex, platform.Platform{}))
	require.Equal(t, "/models/path/obj.eim", env["EI_OBJ_DETECTION_MODEL"])
	require.Equal(t, "/models/path/video.eim", env["EI_V_OBJ_DETECTION_MODEL"])
	require.Equal(t, "/default/video/value", env["MY_VIDEO_ENV"])
	// for common env variable, the last brick wins
	require.Equal(t, "default-common-obj", env["COMMON_ENV"])
}

// mustEdit takes the token every change of an app needs.
func mustEdit(t *testing.T, a *app.ArduinoApp) app.Editable {
	t.Helper()
	editable, err := a.GetAsEditable()
	require.NoError(t, err)
	return editable
}
