// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"io"
	"log/slog"
	"net/http"

	"github.com/arduino/go-paths-helper"
	"github.com/docker/cli/cli/command"

	"github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/internal/render"
)

type AppInstallResponse struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Release string `json:"release"`
	Target  string `json:"target"`
}

// HandleAppInstall installs a release archive as a new app. The appID is not an input:
// the release name the archive holds decides it, and it is reported in the "done" event.
func HandleAppInstall(
	dockerClient command.Cli,
	provisioner *orchestrator.Provision,
	idProvider *appid.Provider,
	cfg config.Configuration,
	plat platform.Platform,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("file")
		if err != nil {
			slog.Error("missing file parameter", "err", err)
			// If the uploaded file is large (more than 32MB) FormFile writes it to disk as a temporary file.
			if orchestrator.IsNoDiskSpace(err) {
				render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Code: string(render.NoDiskSpaceErr), Details: "failed to save uploaded file"})
				return
			}
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "missing required file parameter"})
			return
		}
		defer file.Close()

		queryParams := r.URL.Query()
		prepare := queryParams.Get("prepare") == queryTrue

		tempFile, err := paths.MkTempFile(nil, "app-install-*.tar.gz")
		if err != nil {
			slog.Error("unable to create temp file", "err", err)
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Code: string(render.GenericErr), Details: "internal server error"})
			return
		}
		tempFilePath := paths.NewFromFile(tempFile)
		defer func() { _ = tempFilePath.Remove() }()

		if _, err := io.Copy(tempFile, file); err != nil {
			tempFile.Close()
			slog.Error("unable to save upload to temp file", "err", err)
			code := render.GenericErr
			if orchestrator.IsNoDiskSpace(err) {
				code = render.NoDiskSpaceErr
			}
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Code: string(code), Details: "failed to save uploaded file"})
			return
		}
		tempFile.Close()

		sseStream, err := render.NewSSEStream(r.Context(), w)
		if err != nil {
			slog.Error("unable to create SSE stream", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to create SSE stream"})
			return
		}
		defer sseStream.Close()

		type progress struct {
			Name     string  `json:"name"`
			Progress float32 `json:"progress"`
			Current  int64   `json:"current,omitempty"`
			Total    int64   `json:"total,omitempty"`
		}

		result, err := orchestrator.InstallRelease(r.Context(), dockerClient, provisioner, tempFilePath, idProvider, cfg, plat, prepare, func(item orchestrator.StreamMessage) {
			switch item.GetType() {
			case orchestrator.ProgressType:
				sseStream.Send(render.SSEEvent{Type: render.ProgressEvent, Data: progress(*item.GetProgress())})
			case orchestrator.InfoType:
				sseStream.Send(render.SSEEvent{Type: render.MessageEvent, Data: render.SSELog{Message: item.GetData()}})
			}
		})
		if err != nil {
			sseStream.SendError(render.SSEErrorData{Code: appErrorCode(err), Message: err.Error()})
			return
		}

		sseStream.Send(render.SSEEvent{Type: render.DoneEvent, Data: AppInstallResponse{
			ID:      result.AppID.String(),
			Name:    result.Name,
			Release: result.Release.ID,
			Target:  result.Release.Target,
		}})
	}
}
