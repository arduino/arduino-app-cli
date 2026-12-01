// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/arduino/go-paths-helper"
	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/api/handlers"
	"github.com/arduino/arduino-app-cli/internal/e2e"
	"github.com/arduino/arduino-app-cli/internal/e2e/client"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
)

// SSE event type and the error code the stream teardown always emits.
const (
	sseEventError       = "error"
	sseEventData        = "data"
	sseEventDone        = "done"
	sseCodeServerClosed = "SERVER_CLOSED"
)

var ARM64Arch = "arm64"

func GetHttpclient(t *testing.T, opts ...e2e.ArduinoAppCLIOption) *client.ClientWithResponses {
	t.Helper()
	c, _ := GetHttpclientAndAddr(t, opts...)
	return c
}

// GetHttpclientAndAddr returns the HTTP client together with the daemon base URL.
// Use this when you need to make raw HTTP requests (e.g. SSE streams).
func GetHttpclientAndAddr(t *testing.T, opts ...e2e.ArduinoAppCLIOption) (*client.ClientWithResponses, string) {
	t.Helper()
	cli := e2e.CreateEnvForDaemon(t, opts...)
	httpClient, err := client.NewClientWithResponses(cli.DaemonAddr)
	require.NoError(t, err)
	return httpClient, cli.DaemonAddr
}

func newSSEClient(req *http.Request) (events chan Event, err error) {
	resp, err := http.DefaultClient.Do(req) //nolint
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("got response status code %d", resp.StatusCode)
	}
	events = make(chan Event)
	go loop(resp.Body, events)
	return events, nil
}

type Event struct {
	ID    string
	Event string
	Data  []byte // json
}

func loop(r io.ReadCloser, events chan Event) {
	defer r.Close()
	reader := bufio.NewReader(r)

	evt := Event{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			close(events)
			return
		}
		switch {
		case strings.HasPrefix(line, "data:"):
			evt.Data = []byte(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		case strings.HasPrefix(line, "event:"):
			evt.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "id:"):
			evt.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "\n"):
			events <- evt
		default:
			fmt.Fprintf(os.Stderr, "Unknown line: '%s'", line)
			close(events)
		}
	}
}

// startApp starts the app and fails the test on any error the start stream reports.
func startApp(t *testing.T, httpClient *client.ClientWithResponses, appID string) {
	t.Helper()
	startResp, err := httpClient.StartApp(t.Context(), appID, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, startResp.StatusCode)
	defer startResp.Body.Close() // loop closes it too, but the linter cannot see that
	startEvents := make(chan Event)
	go loop(startResp.Body, startEvents)
	for event := range startEvents {
		t.Logf("start event: %s %s", event.Event, string(event.Data))
		if event.Event != sseEventError {
			continue
		}
		var errData struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(event.Data, &errData))
		// SERVER_CLOSED is emitted by the SSE teardown on every stream; ignore it.
		if errData.Code == sseCodeServerClosed {
			continue
		}
		t.Fatalf("app failed to start: code=%s message=%s", errData.Code, errData.Message)
	}
}

// waitForLog fails the test when the containers of the app, main or bricks, do not print
// message within 30 seconds.
func waitForLog(t *testing.T, httpClient *client.ClientWithResponses, appID, filter, message string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	logsResp, err := httpClient.GetAppLogs(ctx, appID, &client.GetAppLogsParams{Filter: new(filter)})
	require.NoError(t, err)
	defer logsResp.Body.Close()
	require.Equal(t, http.StatusOK, logsResp.StatusCode)
	logEvents := make(chan Event)
	go loop(logsResp.Body, logEvents)
	for event := range logEvents {
		if event.Event != "message" {
			continue
		}
		var payload handlers.ResponseLogs
		require.NoError(t, json.Unmarshal(event.Data, &payload))
		if strings.Contains(payload.Message, message) {
			return
		}
	}
	t.Fatalf("the %s containers did not print %q", filter, message)
}

// restartApp restarts the app through the restart endpoint and returns the messages of
// the stream, one per line.
func restartApp(t *testing.T, httpClient *client.ClientWithResponses, appID string, force bool) string {
	t.Helper()
	restartResp, err := httpClient.RestartApp(t.Context(), appID, &client.RestartAppParams{Force: &force})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, restartResp.StatusCode)
	defer restartResp.Body.Close() // loop closes it too, but the linter cannot see that
	restartEvents := make(chan Event)
	go loop(restartResp.Body, restartEvents)
	var messages strings.Builder
	for event := range restartEvents {
		t.Logf("restart event: %s %s", event.Event, string(event.Data))
		switch event.Event {
		case "message":
			var msg struct {
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(event.Data, &msg))
			messages.WriteString(msg.Message + "\n")
		case sseEventError:
			var errData struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(event.Data, &errData))
			// SERVER_CLOSED is emitted by the SSE teardown on every stream; ignore it.
			if errData.Code == sseCodeServerClosed {
				continue
			}
			t.Fatalf("app failed to restart: code=%s message=%s", errData.Code, errData.Message)
		}
	}
	return messages.String()
}

type appContainer struct {
	ID        string
	StartedAt string
}

// mainContainer is the running main container of the app at appDir.
func mainContainer(t *testing.T, appDir *paths.Path) appContainer {
	t.Helper()
	id, err := exec.CommandContext(t.Context(), "docker", "ps", "-q", //nolint:gosec
		"--filter", "label="+orchestrator.DockerAppMainLabel+"=true",
		"--filter", "label="+orchestrator.DockerAppPathLabel+"="+appDir.String(),
	).Output()
	require.NoError(t, err)
	require.NotEmpty(t, strings.TrimSpace(string(id)))
	out, err := exec.CommandContext(t.Context(), "docker", "inspect", "-f", "{{.Id}} {{.State.StartedAt}}", strings.TrimSpace(string(id))).Output() //nolint:gosec
	require.NoError(t, err)
	fields := strings.Fields(string(out))
	require.Len(t, fields, 2)
	return appContainer{ID: fields[0], StartedAt: fields[1]}
}

// skipWithoutModelsImage skips a test that reads what the models-downloader container
// reports. That image is arm64 only.
func skipWithoutModelsImage(t *testing.T) {
	t.Helper()
	if runtime.GOARCH != ARM64Arch {
		t.Skipf("Skipping test: requires arm64 architecture, currently running on %s", runtime.GOARCH)
	}
}
