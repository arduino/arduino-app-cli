// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"

	"go.bug.st/downloader/v3"

	"github.com/arduino/arduino-app-cli/internal/api/models"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/internal/render"
)

func HandleBrickList(brickService *bricks.Service, platform platform.Platform, cfg config.Configuration, downloadConfig downloader.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Downloads the index if missing or stale. On failure the saved index, or only the installed bricks, are listed.
		if cfg.BricksIndex != nil {
			if _, err := bricksindex.LoadOrUpdateRemoteIndex(r.Context(), downloadConfig, cfg.BricksIndex, cfg.BricksIndexDir(), nil,
				func(msg string) { slog.Warn("bricks index not updated", slog.String("reason", msg)) }); err != nil {
				slog.Error("bricks index not available", slog.String("error", err.Error()))
			}
		}
		if query := r.URL.Query().Get("query"); query != "" {
			render.EncodeResponse(w, http.StatusOK, brickService.Search(query, platform))
			return
		}
		render.EncodeResponse(w, http.StatusOK, brickService.List(platform))
	}
}

func HandleAppBrickInstancesList(
	brickService *bricks.Service,
	idProvider *appid.Provider,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appId, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, models.ErrorResponse{Details: "invalid app id"})
			return
		}
		appPath := appId.ToPath()

		app, err := app.Load(appPath)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()), slog.String("path", appId.String()))
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to find the app"})
			return
		}

		res := brickService.AppBrickInstancesList(&app)
		render.EncodeResponse(w, http.StatusOK, res)
	}
}

func HandleAppBrickInstanceDetails(
	brickService *bricks.Service,
	idProvider *appid.Provider,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appId, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, models.ErrorResponse{Details: "invalid app id"})
			return
		}
		appPath := appId.ToPath()

		app, err := app.Load(appPath)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()), slog.String("path", appId.String()))
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to find the app"})
			return
		}

		brickID := r.PathValue("brickID")
		if brickID == "" {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "brickID must be set"})
			return
		}

		res, err := brickService.AppBrickInstanceDetails(r.Context(), &app, brickID)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to obtain brick details"})
			return
		}
		render.EncodeResponse(w, http.StatusOK, res)
	}
}

// decodeRequestModel turns the brick request's model id into the plain form app.yaml
// holds. A request naming no model is left alone.
func decodeRequestModel(req *bricks.BrickCreateUpdateRequest) error {
	if req.Model == nil || *req.Model == "" {
		return nil
	}
	id, err := models.DecodeModelID(*req.Model)
	if err != nil {
		return err
	}
	req.Model = &id
	return nil
}

func HandleBrickCreate(
	brickService *bricks.Service,
	idProvider *appid.Provider,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appId, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, models.ErrorResponse{Details: "invalid app id"})
			return
		}
		app, ok := loadEditableApp(w, appId)
		if !ok {
			return
		}

		id := r.PathValue("brickID")
		if id == "" {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "brickID must be set"})
			return
		}

		var req bricks.BrickCreateUpdateRequest

		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			slog.Error("Failed to decode request body", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "invalid request body"})
			return
		}

		req.ID = id
		if err := decodeRequestModel(&req); err != nil {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: err.Error()})
			return
		}

		err = brickService.BrickCreate(r.Context(), req, app)
		if err != nil {
			slog.Error("Unable to create brick", slog.String("error", err.Error()))
			// TODO: handle the other errors of an invalid request
			if errors.Is(err, bricksindex.ErrInvalidAppBrick) || errors.Is(err, bricks.ErrBrickNotInstalled) {
				render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: err.Error()})
				return
			}
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "error while creating or updating brick"})
			return
		}
		render.EncodeResponse(w, http.StatusOK, nil)
	}
}

func HandleBrickDetails(brickService *bricks.Service, idProvider *appid.Provider,
	cfg config.Configuration, platform platform.Platform) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("brickID")
		if id == "" {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "id must be set"})
			return
		}
		res, err := brickService.BricksDetails(r.Context(), id, idProvider, cfg, platform)
		if err != nil {
			if errors.Is(err, bricks.ErrBrickNotFound) {
				details := fmt.Sprintf("brick with id %q not found", id)
				render.EncodeResponse(w, http.StatusNotFound, models.ErrorResponse{Details: details})
				return
			}
			slog.Error("bricks details failed", slog.String("error", err.Error()))
			details := fmt.Sprintf("error getting brick details for id %q", id)
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: details})
			return
		}
		render.EncodeResponse(w, http.StatusOK, res)
	}
}

func HandleBrickUpdates(
	brickService *bricks.Service,
	idProvider *appid.Provider,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appId, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, models.ErrorResponse{Details: "invalid app id"})
			return
		}
		// A release takes one change, its secrets, which the service is what gates.
		appPath := appId.ToPath()

		app, err := app.Load(appPath)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()), slog.String("path", appId.String()))
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to find the app"})
			return
		}

		id := r.PathValue("brickID")
		if id == "" {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "brickID must be set"})
			return
		}

		var req bricks.BrickCreateUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			slog.Error("Failed to decode request body", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "invalid request body"})
			return
		}

		req.ID = id
		if err := decodeRequestModel(&req); err != nil {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: err.Error()})
			return
		}
		err = brickService.BrickUpdate(r.Context(), req, app)
		if err != nil {
			slog.Error("Unable to update the brick", slog.String("error", err.Error()))
			if errors.Is(err, bricks.ErrReleaseSecretsOnly) {
				render.EncodeResponse(w, http.StatusForbidden, models.ErrorResponse{Details: err.Error()})
				return
			}
			if errors.Is(err, bricks.ErrVersionNotUpdatable) {
				render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: err.Error()})
				return
			}
			render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to update the brick"})

			return
		}

		// TODO decide what we need to return
		render.EncodeResponse(w, http.StatusOK, nil)
	}
}

func HandleBrickDelete(
	brickService *bricks.Service,
	idProvider *appid.Provider,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appId, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, models.ErrorResponse{Details: "invalid app id"})
			return
		}
		app, ok := loadEditableApp(w, appId)
		if !ok {
			return
		}

		id := r.PathValue("brickID")
		log.Printf("DEBUG: Received brickID: '%s'", id)
		if id == "" {
			render.EncodeResponse(w, http.StatusBadRequest, models.ErrorResponse{Details: "brickID must be set"})
			return
		}
		err = brickService.BrickDelete(app, id)
		if err != nil {
			switch {
			case errors.Is(err, bricks.ErrBrickNotFound):
				slog.Error("brick not found", "id", id, "error", err)
				render.EncodeResponse(w, http.StatusNotFound, models.ErrorResponse{Details: "brick not found"})

			case errors.Is(err, bricks.ErrCannotSaveBrick):
				slog.Error("Internal error saving brick instance", "id", id, "error", err)
				render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "unable to delete the app"})

			default:
				slog.Error("Unexpected error deleting brick", "id", id, "error", err)
				render.EncodeResponse(w, http.StatusInternalServerError, models.ErrorResponse{Details: "A server error occurred while finalizing the deletion."})
			}
			return
		}

		render.EncodeResponse(w, http.StatusOK, nil)
	}
}
