// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package ssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/arduino/arduino-app-cli/pkg/x/ports"
)

func TestForwardRemoteClose(t *testing.T) {
	logs := captureLogs(t)
	remoteDone := make(chan struct{})
	conn := dialForward(t, func(ch ssh.Channel) {
		defer close(remoteDone)
		_, _ = io.WriteString(ch, "bye")
		// Like sshd: when the service closes, send EOF but keep the channel open
		// until the client side ends too.
		_ = ch.CloseWrite()
		_, _ = io.Copy(io.Discard, ch)
	})

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	got, err := io.ReadAll(conn)
	require.NoError(t, err, "the local connection must be closed when the remote side closes")
	require.Equal(t, "bye", string(got))

	waitClosed(t, remoteDone)
	require.Empty(t, logs.String())
}

func TestForwardClientHalfClose(t *testing.T) {
	logs := captureLogs(t)
	response := bytes.Repeat([]byte("0123456789abcdef"), 256*1024) // 4 MiB, more than the SSH window
	request := make(chan string, 1)
	conn := dialForward(t, func(ch ssh.Channel) {
		got, _ := io.ReadAll(ch)
		request <- string(got)
		time.Sleep(100 * time.Millisecond)
		_, _ = ch.Write(response)
	})

	_, err := io.WriteString(conn, "request")
	require.NoError(t, err)
	require.NoError(t, conn.CloseWrite())

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	got, err := io.ReadAll(conn)
	require.NoError(t, err)
	require.True(t, bytes.Equal(response, got), "got %d bytes, want %d", len(got), len(response))
	require.Equal(t, "request", <-request)
	require.Empty(t, logs.String())
}

func waitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		require.Fail(t, "the remote connection was not closed")
	}
}

// dialForward connects to a port forwarded through an in-process SSH server.
// The handler plays the remote service, the channel is closed when it returns.
func dialForward(t *testing.T, handler func(ssh.Channel)) *net.TCPConn {
	t.Helper()

	conn, err := FromHost("user", "password", startSSHServer(t, handler))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	port, err := ports.GetAvailable()
	require.NoError(t, err)
	require.NoError(t, conn.Forward(t.Context(), port, 8800))

	local, err := net.Dial("tcp", fmt.Sprintf("localhost:%d", port))
	require.NoError(t, err)
	t.Cleanup(func() { _ = local.Close() })
	return local.(*net.TCPConn)
}

func startSSHServer(t *testing.T, handler func(ssh.Channel)) string {
	t.Helper()

	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		tcp, err := listener.Accept()
		if err != nil {
			return
		}
		defer tcp.Close()
		_, channels, requests, err := ssh.NewServerConn(tcp, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			ch, reqs, err := newChannel.Accept()
			if err != nil {
				return
			}
			go ssh.DiscardRequests(reqs)
			go func() {
				defer ch.Close()
				handler(ch)
			}()
		}
	}()
	return listener.Addr().String()
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	logs := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}
