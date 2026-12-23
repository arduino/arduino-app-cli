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
// pullImages runs on the downloaded brick before it is installed; a disk with no free space wraps
// bricksindex.ErrInsufficientStorage.
func HandleInstallBrick(
	cfg config.Configuration,
	bricksLoader *bricksindex.Loader,
	plat platform.Platform,
	downloadConfig downloader.Config,
	pullImages func(ctx context.Context, b bricksindex.Brick, onLine func(string), onProgress func(label string, curr, total int64)) error,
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
		_, err := bricksindex.LoadOrUpdateRemoteIndex(r.Context(), downloadConfig, cfg.BricksIndex, cfg.BricksIndexDir(), nil,
			func(msg string) { warning = msg })
		if err != nil {
			slog.Error("bricks index not available", "error", err)
			render.EncodeResponse(w, http.StatusServiceUnavailable, render.ErrorResponse{Details: fmt.Sprintf("bricks index not available: %v", err)})
			return
		}
		// The remote bricks index, as it was just loaded or updated, is in a new load.
		brick, release, err := bricksLoader.Load().FindRemoteRelease(id, version, plat)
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
		pull := func(b bricksindex.Brick) error { return pullImages(r.Context(), b, stream.message, stream.progress) }
		installed, err := bricksindex.Install(r.Context(), downloadConfig, cfg.BricksDir(), brick, release, plat,
			func(downloaded, total int64) { stream.progress(ref, downloaded, total) }, pull)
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
	sse render.SSESender
}

func (s *brickInstallStream) message(msg string) {
	s.sse.Send(render.SSEEvent{Type: render.MessageEvent, Data: render.SSELog{Message: msg}})
}

func (s *brickInstallStream) progress(name string, current, total int64) {
	var progress float32
	if total > 0 {
		progress = float32(current) / float32(total) * 100
	}
	s.sse.Send(render.SSEEvent{Type: render.ProgressEvent, Data: render.SSEProgress{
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
