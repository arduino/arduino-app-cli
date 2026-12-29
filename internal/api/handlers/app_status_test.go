// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/docker/cli/cli/command"
	"github.com/docker/cli/cli/flags"
	dockerClient "github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// fakeEventsClient is a Docker client without containers nor events.
type fakeEventsClient struct {
	dockerClient.APIClient
}

func (fakeEventsClient) Ping(context.Context, dockerClient.PingOptions) (dockerClient.PingResult, error) {
	return dockerClient.PingResult{}, errors.New("docker daemon not reachable")
}

func (fakeEventsClient) ContainerList(context.Context, dockerClient.ContainerListOptions) (dockerClient.ContainerListResult, error) {
	return dockerClient.ContainerListResult{}, nil
}

func (fakeEventsClient) Events(ctx context.Context, _ dockerClient.EventsListOptions) dockerClient.EventsResult {
	errs := make(chan error, 1)
	context.AfterFunc(ctx, func() { errs <- ctx.Err() })
	return dockerClient.EventsResult{Err: errs}
}

func TestHandlerAppStatusEventsFormat(t *testing.T) {
	tmp := paths.New(t.TempDir())
	cfg := config.New(tmp.Join("apps"), tmp.Join("data"), config.RunnerVersion)
	require.NoError(t, cfg.ReleasesDir().MkdirAll())
	appDir := cfg.AppsDir().Join("blink")
	require.NoError(t, appDir.Join("python").MkdirAll())
	require.NoError(t, appDir.Join("python", "main.py").WriteFile([]byte("print('hello')\n")))
	require.NoError(t, appDir.Join("app.yaml").WriteFile([]byte("name: Blink\nicon: 😃\ndescription: My app\n")))

	docker, err := command.NewDockerCli(command.WithAPIClient(fakeEventsClient{}), command.WithBaseContext(t.Context()))
	require.NoError(t, err)
	require.NoError(t, docker.Initialize(&flags.ClientOptions{}))

	plat := platform.Platform{BoardName: "unoq"}
	srv := httptest.NewServer(HandlerAppStatus(docker, appid.NewAppProvider(cfg, plat), &bricksindex.BricksIndex{}, cfg, plat))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	lines := bufio.NewScanner(resp.Body)
	requireEvent := func(event, data string) {
		t.Helper()
		var got []string
		for lines.Scan() && lines.Text() != "" {
			got = append(got, lines.Text())
		}
		require.Len(t, got, 2)
		require.Equal(t, "event: "+event, got[0])
		payload, ok := strings.CutPrefix(got[1], "data: ")
		require.True(t, ok)
		require.JSONEq(t, data, payload)
	}

	// The folders are watched before the first list is sent.
	requireEvent("app", `{"id":"dXNlcjpibGluaw","name":"Blink","description":"My app","icon":"😃","status":"uninitialized","example":false,"default":false,"release":false}`)

	require.NoError(t, appDir.Rename(cfg.AppsDir().Join("new")))
	requireEvent("app_deleted", `{"id":"dXNlcjpibGluaw"}`)
	requireEvent("app_created", `{"id":"dXNlcjpuZXc","name":"Blink","description":"My app","icon":"😃","status":"uninitialized","example":false,"default":false,"release":false}`)
}
