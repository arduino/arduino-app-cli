// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arduino/arduino-app-cli/internal/releasebuild"
	"github.com/arduino/arduino-app-cli/internal/update"
)

// openHookWriter calls onOpen when the headers are sent.
type openHookWriter struct {
	http.ResponseWriter
	once   sync.Once
	onOpen func()
}

func (w *openHookWriter) Flush() {
	w.ResponseWriter.(http.Flusher).Flush()
	w.once.Do(w.onOpen)
}

// firstLineAfterOpen returns the first line of the stream, for an event published as soon as it opens.
func firstLineAfterOpen(t *testing.T, handler http.Handler, publish func()) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(&openHookWriter{ResponseWriter: w, onOpen: publish}, r)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	lines := bufio.NewScanner(resp.Body)
	require.True(t, lines.Scan(), "the event published on open is lost")
	return lines.Text()
}

func TestHandleAppBuildEventsKeepsEventsPublishedOnOpen(t *testing.T) {
	broker := releasebuild.NewEventBroker()
	line := firstLineAfterOpen(t, HandleAppBuildEvents(broker), func() {
		broker.PublishDone("id", "app", "unoq")
	})
	require.Equal(t, "event: done", line)
}

// fakeUpdateService closes upgraded once its event has been published.
type fakeUpdateService struct {
	upgraded chan struct{}
}

func (fakeUpdateService) ListUpgradablePackages(context.Context, func(update.UpgradablePackage) bool) ([]update.UpgradablePackage, error) {
	return nil, nil
}

func (s fakeUpdateService) UpgradePackages(_ context.Context, _ []update.PackageInfo, eventCB update.EventCallback) error {
	eventCB(update.NewDataEvent(update.StartEvent, "start"))
	close(s.upgraded)
	return nil
}

func TestHandleUpdateEventsKeepsEventsPublishedOnOpen(t *testing.T) {
	arduino := fakeUpdateService{upgraded: make(chan struct{})}
	deb := fakeUpdateService{upgraded: make(chan struct{})}
	updater := update.NewManager(deb, arduino)
	line := firstLineAfterOpen(t, HandleUpdateEvents(updater), func() {
		if err := updater.UpgradePackages(t.Context(), nil); err != nil {
			t.Error(err)
			return
		}
		<-arduino.upgraded
		<-deb.upgraded
	})
	require.Equal(t, "event: starting", line)
}
