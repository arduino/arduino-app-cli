// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"log/slog"
	"net/http"

	"github.com/docker/cli/cli/command"

	"github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/render"
)

type appDeletedEvent struct {
	ID appid.ID `json:"id"`
}

func HandlerAppStatus(
	dockerCli command.Cli,
	idProvider *appid.Provider,
	cfg config.Configuration,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Subscribe before the stream opens: a client that fetches the app list on open misses no change.
		appStatusEvents := orchestrator.AppStatusEvents(r.Context(), cfg, dockerCli, idProvider)

		sseStream, err := render.NewSSEStream(r.Context(), w)
		if err != nil {
			slog.Error("Unable to create SSE stream", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to create SSE stream"})
			return
		}
		defer sseStream.Close()

		stopWatch, err := orchestrator.WatchApps(r.Context(), cfg, idProvider,
			func(app orchestrator.AppInfo) {
				sseStream.Send(render.SSEEvent{Type: "app_created", Data: app})
			},
			func(id appid.ID) {
				sseStream.Send(render.SSEEvent{Type: "app_deleted", Data: appDeletedEvent{ID: id}})
			},
		)
		if err != nil {
			slog.Error("Unable to watch the apps", slog.String("error", err.Error()))
		} else {
			defer stopWatch()
		}

		// TODO: remove when App Lab fetches the app list on open. Until then it does so only on an "app" event.
		sseStream.Send(render.SSEEvent{Type: "app", Data: struct{}{}})

		for appStatus, err := range appStatusEvents {
			if err != nil {
				sseStream.SendError(render.SSEErrorData{Code: render.InternalServiceErr, Message: err.Error()})
				continue
			}
			sseStream.Send(render.SSEEvent{Type: "app", Data: appStatus})
		}
	}
}
