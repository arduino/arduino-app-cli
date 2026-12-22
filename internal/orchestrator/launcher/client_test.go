// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package launcher

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testApp = "/app"

// fakeLauncher answers every connection with the reply of handle, recording the requests.
type fakeLauncher struct {
	socket   string
	requests chan request
}

// shortTempDir is a temporary folder for a socket: macOS limits socket paths to 104 bytes,
// and t.TempDir() is often longer.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "l")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func newFakeLauncher(t *testing.T, handle func(cmd string) string) *fakeLauncher {
	t.Helper()
	socket := filepath.Join(shortTempDir(t), SocketName)

	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	fake := &fakeLauncher{socket: socket, requests: make(chan request, 16)}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil {
					return
				}
				var req request
				if json.Unmarshal(line, &req) != nil {
					return
				}
				fake.requests <- req
				if reply := handle(req.Cmd); reply != "" {
					_, _ = conn.Write([]byte(reply + "\n"))
				}
			}()
		}
	}()
	return fake
}

func TestClientRequests(t *testing.T) {
	fake := newFakeLauncher(t, func(cmd string) string {
		switch cmd {
		case cmdStart:
			return `{"ok":true,"pid":42,"started_at":"2026-10-13T10:00:00.5+00:00","runner":"python","timings":{"stop_ms":12.5,"fork_ms":3}}`
		case cmdStatus:
			return `{"ok":true,"child":{"app":"/app","pid":42,"started_at":"2026-10-13T10:00:00+00:00","runner":"python","stopping":false},` +
				`"last":{"app":"/app","pid":41,"exit_code":1,"signal":null,"ended_at":"2026-10-13T09:59:00+00:00"},"stale":false,` +
				`"preload":{"modules":["numpy"]},"version":"1.0","uptime_s":3.5}`
		default:
			return `{"ok":true,"stale":true}`
		}
	})
	client := New(fake.socket, time.Second)
	ctx := context.Background()

	t.Run("start with the app environment", func(t *testing.T) {
		resp, err := client.Start(ctx, map[string]string{"FOO": "bar"})
		require.NoError(t, err)
		assert.Equal(t, request{Cmd: cmdStart, Env: map[string]string{"FOO": "bar"}}, <-fake.requests)
		assert.Equal(t, 42, resp.PID)
		assert.Equal(t, "python", resp.Runner)
		assert.Equal(t, Timings{StopMs: 12.5, ForkMs: 3}, resp.Timings)
		assert.Equal(t, time.Date(2026, 10, 13, 10, 0, 0, 5e8, time.UTC), resp.StartedAt.UTC())
	})

	t.Run("start without environment sends none", func(t *testing.T) {
		_, err := client.Start(ctx, nil)
		require.NoError(t, err)
		assert.Equal(t, request{Cmd: cmdStart}, <-fake.requests)
	})

	t.Run("status", func(t *testing.T) {
		resp, err := client.Status(ctx)
		require.NoError(t, err)
		<-fake.requests
		require.NotNil(t, resp.Child)
		assert.Equal(t, Child{App: testApp, PID: 42, StartedAt: resp.Child.StartedAt, Runner: "python"}, *resp.Child)
		require.NotNil(t, resp.Last)
		assert.Equal(t, 41, resp.Last.PID)
		assert.Equal(t, 1, *resp.Last.ExitCode)
		assert.Nil(t, resp.Last.Signal)
		assert.Equal(t, "1.0", resp.Version)
		assert.InDelta(t, 3.5, resp.UptimeS, 0)
	})
}

func TestClientStatusWithoutChild(t *testing.T) {
	fake := newFakeLauncher(t, func(string) string { return `{"ok":true,"child":null,"last":null,"version":"1.0"}` })
	resp, err := New(fake.socket, time.Second).Status(context.Background())
	require.NoError(t, err)
	assert.Nil(t, resp.Child)
	assert.Nil(t, resp.Last)
}

func TestClientErrors(t *testing.T) {
	t.Run("a refusal carries its code", func(t *testing.T) {
		fake := newFakeLauncher(t, func(string) string {
			return `{"ok":false,"error":{"code":"busy","message":"the launcher is shutting down"}}`
		})
		_, err := New(fake.socket, time.Second).Start(context.Background(), nil)
		var launcherErr *Error
		require.ErrorAs(t, err, &launcherErr)
		assert.Equal(t, CodeBusy, launcherErr.Code)
		assert.Equal(t, "the launcher is shutting down", launcherErr.Message)
		assert.True(t, IsCode(err, CodeBusy))
	})

	t.Run("a stale container", func(t *testing.T) {
		fake := newFakeLauncher(t, func(string) string {
			return `{"ok":false,"error":{"code":"stale","message":"the dependencies of /app changed"}}`
		})
		_, err := New(fake.socket, time.Second).Start(context.Background(), nil)
		assert.True(t, IsCode(err, CodeStale))
	})

	t.Run("no socket", func(t *testing.T) {
		_, err := New(filepath.Join(shortTempDir(t), "missing.sock"), time.Second).Status(context.Background())
		require.ErrorContains(t, err, "cannot reach the app launcher")
		require.ErrorIs(t, err, ErrNotListening)
		assert.False(t, IsCode(err, CodeInternal))
	})

	t.Run("a socket left without a listener", func(t *testing.T) {
		socket := filepath.Join(shortTempDir(t), SocketName)
		listener, err := net.Listen("unix", socket)
		require.NoError(t, err)
		listener.(*net.UnixListener).SetUnlinkOnClose(false)
		require.NoError(t, listener.Close())
		require.FileExists(t, socket)

		_, err = New(socket, time.Second).Start(context.Background(), nil)
		require.ErrorIs(t, err, ErrNotListening)
	})

	t.Run("no answer within the timeout", func(t *testing.T) {
		fake := newFakeLauncher(t, func(string) string {
			time.Sleep(time.Second)
			return ""
		})
		started := time.Now()
		_, err := New(fake.socket, 100*time.Millisecond).Status(context.Background())
		require.ErrorContains(t, err, "no answer from the app launcher")
		assert.Less(t, time.Since(started), 500*time.Millisecond)
	})

	t.Run("invalid answer", func(t *testing.T) {
		fake := newFakeLauncher(t, func(string) string { return "not json" })
		_, err := New(fake.socket, time.Second).Status(context.Background())
		require.ErrorContains(t, err, "invalid answer")
	})
}

func TestClientAcceptsOnlyTheApprovedPeer(t *testing.T) {
	fake := newFakeLauncher(t, func(string) string { return `{"ok":true}` })
	previous := peerPID
	peerPID = func(net.Conn) (int, error) { return 4242, nil }
	t.Cleanup(func() { peerPID = previous })

	var seen int
	approve := func(pid int) error { seen = pid; return nil }
	_, err := New(fake.socket, time.Second).WithPeer(approve).Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 4242, seen, "the check sees the peer pid")
	<-fake.requests

	refuse := func(int) error { return errors.New("not the launcher") }
	_, err = New(fake.socket, time.Second).WithPeer(refuse).WithTimeout(time.Second).Status(context.Background())
	require.ErrorIs(t, err, ErrPeer)
	assert.Equal(t, 0, len(fake.requests), "a refused peer is sent nothing")
}
