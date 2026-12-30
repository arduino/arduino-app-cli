// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"encoding/base64"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

// eventsDeadline is long because a busy machine can stop the tests for some seconds.
const eventsDeadline = 15 * time.Second

func newCreatedAppsConfig(t *testing.T) (config.Configuration, *appid.Provider) {
	t.Helper()
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	require.NoError(t, cfg.AppsDir().MkdirAll())
	require.NoError(t, cfg.ReleasesDir().MkdirAll())
	return cfg, appid.NewAppProvider(cfg, unoQPlatform)
}

func watchCreatedApps(t *testing.T, cfg config.Configuration, idProvider *appid.Provider) <-chan AppInfo {
	t.Helper()
	events := make(chan AppInfo, 10)
	stop := WatchApps(t.Context(), cfg, idProvider, func(info AppInfo) { events <- info }, func(appid.ID) {})
	t.Cleanup(stop)
	return events
}

func writeAppFiles(t *testing.T, dir *paths.Path, name string) {
	t.Helper()
	require.NoError(t, dir.Join("python").MkdirAll())
	require.NoError(t, dir.Join("python", "main.py").WriteFile([]byte("print('hello')\n")))
	require.NoError(t, dir.Join("app.yaml").WriteFile([]byte("name: "+name+"\n")))
}

// requireCreated checks that the given apps, and no others, are notified once each.
func requireCreated(t *testing.T, events <-chan AppInfo, idProvider *appid.Provider, ids ...string) []AppInfo {
	t.Helper()
	want := make([]appid.ID, 0, len(ids))
	for _, id := range ids {
		parsed, err := idProvider.ParseID(id)
		require.NoError(t, err)
		want = append(want, parsed)
	}

	infos := []AppInfo{}
	got := []appid.ID{}
	add := func(info AppInfo) {
		require.Equal(t, StatusUninitialized, info.Status)
		infos = append(infos, info)
		got = append(got, info.ID)
	}

	deadline := time.After(eventsDeadline)
	for len(got) < len(want) {
		select {
		case info := <-events:
			add(info)
		case <-deadline:
			require.ElementsMatch(t, want, got)
		}
	}

	noMore := time.After(createdAppTimeout + time.Second)
	for {
		select {
		case info := <-events:
			add(info)
		case <-noMore:
			require.ElementsMatch(t, want, got)
			return infos
		}
	}
}

func TestWatchAppsCreated(t *testing.T) {
	t.Run("created", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		_, err := CreateApp(CreateAppRequest{Name: "Blink", Icon: "😃"}, &bricksindex.BricksIndex{}, idProvider, cfg)
		require.NoError(t, err)

		infos := requireCreated(t, events, idProvider, "user:blink")
		require.Equal(t, "Blink", infos[0].Name)
		require.Equal(t, "😃", infos[0].Icon)
		require.False(t, infos[0].Release)
	})

	t.Run("imported", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		staging, cleanup, err := app.MkTmpAppDir(cfg.AppsDir(), "blink")
		require.NoError(t, err)
		writeAppFiles(t, staging, "Blink")
		require.NoError(t, staging.Rename(cfg.AppsDir().Join("blink")))
		cleanup()

		requireCreated(t, events, idProvider, "user:blink")
	})

	t.Run("release installed", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		staging, cleanup, err := app.MkTmpAppDir(cfg.ReleasesDir(), "blink-v1")
		require.NoError(t, err)
		writeAppFiles(t, staging, "Blink")
		require.NoError(t, writeReleaseManifest(staging, ReleaseManifest{
			Schema: app.ReleaseManifestSchema, Name: "blink-v1", Target: "unoq", ReleaseLabel: "v1", CreatedAt: createdAt,
		}))
		require.NoError(t, staging.Rename(cfg.ReleasesDir().Join("blink-v1")))
		cleanup()

		info := requireCreated(t, events, idProvider, "release:blink-v1")[0]
		require.True(t, info.Release)
		require.Equal(t, "blink-v1", info.ReleaseID)
		require.Equal(t, "v1", info.ReleaseLabel)
		require.Equal(t, &createdAt, info.CreatedAt)
	})

	t.Run("renamed", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		writeAppFiles(t, cfg.AppsDir().Join("old"), "Old")
		events := watchCreatedApps(t, cfg, idProvider)

		require.NoError(t, cfg.AppsDir().Join("old").Rename(cfg.AppsDir().Join("new")))

		requireCreated(t, events, idProvider, "user:new")
	})

	t.Run("late app.yaml", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		require.NoError(t, cfg.AppsDir().Join("blink").Mkdir())
		time.Sleep(time.Second)
		require.Empty(t, events)
		writeAppFiles(t, cfg.AppsDir().Join("blink"), "Blink")

		requireCreated(t, events, idProvider, "user:blink")
	})

	t.Run("not an app", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		require.NoError(t, cfg.AppsDir().Join("folder").Mkdir())
		require.NoError(t, cfg.AppsDir().Join("file").WriteFile([]byte("hello")))

		requireCreated(t, events, idProvider)
	})

	t.Run("in a subfolder", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		writeAppFiles(t, cfg.AppsDir().Join("group", "blink"), "Blink")

		requireCreated(t, events, idProvider)
	})

	t.Run("two together", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		events := watchCreatedApps(t, cfg, idProvider)

		writeAppFiles(t, cfg.AppsDir().Join("first"), "First")
		writeAppFiles(t, cfg.AppsDir().Join("second"), "Second")

		requireCreated(t, events, idProvider, "user:first", "user:second")
	})

	t.Run("a folder cannot be watched", func(t *testing.T) {
		t.Parallel()
		cfg, idProvider := newCreatedAppsConfig(t)
		require.NoError(t, cfg.ReleasesDir().RemoveAll())
		events := watchCreatedApps(t, cfg, idProvider)

		writeAppFiles(t, cfg.AppsDir().Join("blink"), "Blink")

		requireCreated(t, events, idProvider, "user:blink")
	})
}

func TestWatchAppsDeleted(t *testing.T) {
	const deleted, created = "app_deleted ", "app_created "

	tests := []struct {
		name   string
		change func(t *testing.T, cfg config.Configuration)
		want   []string
	}{
		{
			name: "app deleted",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.AppsDir().Join("blink").RemoveAll())
			},
			want: []string{deleted + "user:blink"},
		},
		{
			name: "release deleted",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.ReleasesDir().Join("blink-v1").RemoveAll())
			},
			want: []string{deleted + "release:blink-v1"},
		},
		{
			name: "app renamed",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.AppsDir().Join("blink").Rename(cfg.AppsDir().Join("new")))
			},
			want: []string{deleted + "user:blink", created + "user:new"},
		},
		{
			name: "app deleted and created again",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.AppsDir().Join("blink").RemoveAll())
				writeAppFiles(t, cfg.AppsDir().Join("blink"), "Blink")
			},
			want: []string{deleted + "user:blink", created + "user:blink"},
		},
		{
			name: "temporary folder deleted",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.AppsDir().Join(".tmp_123").RemoveAll())
			},
		},
		{
			name: "file deleted inside an app",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.AppsDir().Join("blink", "python", "main.py").Remove())
				require.NoError(t, cfg.AppsDir().Join("blink", "app.yaml").Remove())
			},
		},
		{
			name: "watched folders deleted",
			change: func(t *testing.T, cfg config.Configuration) {
				require.NoError(t, cfg.AppsDir().RemoveAll())
				require.NoError(t, cfg.ReleasesDir().RemoveAll())
			},
			want: []string{deleted + "user:blink", deleted + "release:blink-v1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, idProvider := newCreatedAppsConfig(t)
			writeAppFiles(t, cfg.AppsDir().Join("blink"), "Blink")
			writeAppFiles(t, cfg.ReleasesDir().Join("blink-v1"), "Blink")
			require.NoError(t, cfg.AppsDir().Join(".tmp_123").Mkdir())

			events := make(chan string, 10)
			send := func(event string, id appid.ID) {
				decoded, err := base64.RawURLEncoding.DecodeString(id.String())
				assert.NoError(t, err)
				events <- event + string(decoded)
			}
			t.Cleanup(WatchApps(t.Context(), cfg, idProvider,
				func(info AppInfo) { send(created, info.ID) },
				func(id appid.ID) { send(deleted, id) },
			))

			tt.change(t, cfg)

			var got []string
			deadline := time.After(eventsDeadline)
			for len(got) < len(tt.want) {
				select {
				case event := <-events:
					got = append(got, event)
				case <-deadline:
					require.Equal(t, tt.want, got)
				}
			}

			noMore := time.After(createdAppTimeout + time.Second)
			for {
				select {
				case event := <-events:
					got = append(got, event)
					continue
				case <-noMore:
				}
				break
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func TestWatchAppsStop(t *testing.T) {
	stacks := func() string {
		buf := make([]byte, 1<<20)
		return string(buf[:runtime.Stack(buf, true)])
	}

	for _, waiting := range []bool{false, true} {
		cfg, idProvider := newCreatedAppsConfig(t)
		stop := WatchApps(t.Context(), cfg, idProvider, func(AppInfo) {}, func(appid.ID) {})
		if waiting {
			require.NoError(t, cfg.AppsDir().Join("blink").Mkdir())
			require.Eventually(t, func() bool { return strings.Contains(stacks(), "waitCreatedApp") }, time.Second, time.Millisecond)
		}

		start := time.Now()
		stop()
		require.Less(t, time.Since(start), createdAppTimeout/2)
		require.Eventually(t, func() bool {
			s := stacks()
			return !strings.Contains(s, "orchestrator.WatchApps") && !strings.Contains(s, "fsnotify")
		}, time.Second, 10*time.Millisecond)
	}
}
