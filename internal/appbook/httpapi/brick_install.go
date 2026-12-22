// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"go.bug.st/downloader/v3"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/internal/render"
)

type brickInstalled struct {
	ID               string `json:"id"`
	Version          string `json:"version"`
	AlreadyInstalled bool   `json:"already_installed"`
}

// HandleInstallBrick installs a release of a third-party brick from the bricks index: the one of
// the version query parameter or, without it, the latest one. It must support the board.
// prepare runs on the downloaded brick before it is installed, such as the pull of its container
// images; a disk with no free space wraps bricksindex.ErrInsufficientStorage. A nil prepare only
// downloads the brick: it can be configured, and it is prepared where the app runs.
func HandleInstallBrick(
	cfg config.Configuration,
	plat platform.Platform,
	downloadConfig downloader.Config,
	prepare func(ctx context.Context, b bricksindex.Brick, onLine func(string), onProgress func(label string, curr, total int64)) error,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("brickID")
		if err := bricksindex.ValidateBrickID(id); err != nil {
			render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: err.Error()})
			return
		}
		var version *semver.Version
		if query := r.URL.Query(); query.Has("version") {
			v, err := bricksindex.ParseBrickVersion(query.Get("version"))
			if err != nil {
				render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: fmt.Sprintf("invalid version: %v", err)})
				return
			}
			version = v
		}

		// A release that cannot be installed has to be a status, so it is looked up before the stream opens.
		// The warning is sent once the stream opens.
		var warning string
		index, err := bricksindex.LoadOrUpdateRemoteIndex(r.Context(), downloadConfig, cfg.BricksIndex, cfg.BricksIndexDir(), nil,
			func(msg string) { warning = msg })
		if err != nil {
			slog.Error("bricks index not available", "error", err)
			render.EncodeResponse(w, http.StatusServiceUnavailable, render.ErrorResponse{Details: fmt.Sprintf("bricks index not available: %v", err)})
			return
		}
		brick, release, err := index.FindBrickRelease(id, version, plat)
		if err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, bricksindex.ErrBrickNotFound), errors.Is(err, bricksindex.ErrReleaseNotFound):
				status = http.StatusNotFound
			case errors.Is(err, bricksindex.ErrUnsupportedBoard):
				status = http.StatusBadRequest
			}
			render.EncodeResponse(w, status, render.ErrorResponse{Details: err.Error()})
			return
		}

		sseStream, err := render.NewSSEStream(r.Context(), w)
		if err != nil {
			slog.Error("unable to create SSE stream", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to create SSE stream"})
			return
		}
		defer sseStream.Close()

		ref := id + "@" + release.Version.String()
		stream := &brickInstallStream{sse: sseStream}
		if warning != "" {
			stream.message(warning)
		}
		var prepareBrick func(bricksindex.Brick) error
		if prepare != nil {
			prepareBrick = func(b bricksindex.Brick) error { return prepare(r.Context(), b, stream.message, stream.progress) }
		}
		installed, err := bricksindex.Install(r.Context(), downloadConfig, cfg.BricksDir(), brick, release, plat,
			func(downloaded, total int64) { stream.progress(ref, downloaded, total) }, prepareBrick)
		if err != nil {
			slog.Error("unable to install brick", "brick", ref, "error", err)
			stream.sendError(err)
			return
		}
		sseStream.Send(render.SSEEvent{Type: render.DoneEvent, Data: brickInstalled{
			ID:               id,
			Version:          release.Version.String(),
			AlreadyInstalled: installed.AlreadyInstalled,
		}})
	}
}

// brickInstallStream sends the events of a brick install as SSE, in the shape of the events of
// the model installs. After the stream opens, a failure is an event, not an HTTP status.
type brickInstallStream struct {
	sse sseSender
}

// sseSender is the part of render.SSEStream a stream needs. An interface so a test can record the events.
type sseSender interface {
	Send(event render.SSEEvent)
	SendError(event render.SSEErrorData)
}

type sseLog struct {
	Message string `json:"message"`
}

type sseProgress struct {
	Name     string  `json:"name"`
	Total    int64   `json:"total"`
	Current  int64   `json:"current"`
	Progress float32 `json:"progress"`
}

func (s *brickInstallStream) message(msg string) {
	s.sse.Send(render.SSEEvent{Type: render.MessageEvent, Data: sseLog{Message: msg}})
}

func (s *brickInstallStream) progress(name string, current, total int64) {
	var progress float32
	if total > 0 {
		progress = float32(current) / float32(total) * 100
	}
	s.sse.Send(render.SSEEvent{Type: render.ProgressEvent, Data: sseProgress{
		Name: name, Current: current, Total: total, Progress: progress,
	}})
}

func (s *brickInstallStream) sendError(err error) {
	if errors.Is(err, bricksindex.ErrInsufficientStorage) {
		s.sse.SendError(render.SSEErrorData{Code: "insufficient_storage", Message: err.Error()})
		return
	}
	s.sse.SendError(render.SSEErrorData{Code: render.InternalServiceErr, Message: err.Error()})
}
