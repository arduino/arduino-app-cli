// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/render"
)

func HandleAppDetails(
	bricksIndex *bricksindex.BricksIndex,
	idProvider *appid.Provider,
	cfg config.Configuration,
	hooks Hooks,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, render.ErrorResponse{Details: "invalid id"})
			return
		}

		app, err := app.Load(id.ToPath())
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()), slog.String("path", id.String()))
			render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to find the app"})
			return
		}

		res, err := appbook.AppDetails(r.Context(), app, hooks.detailsStatus(app), bricksIndex, idProvider, cfg)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to find the app"})
			return
		}
		render.EncodeResponse(w, http.StatusOK, res)
	}
}

type EditRequest struct {
	Name        *string `json:"name" example:"My Awesome App" description:"application name"`
	Icon        *string `json:"icon" example:"💻" description:"application icon"`
	Description *string `json:"description" example:"This is my awesome app" description:"application description"`
	Default     *bool   `json:"default"`
}

func HandleAppDetailsEdits(
	bricksIndex *bricksindex.BricksIndex,
	idProvider *appid.Provider,
	cfg config.Configuration,
	hooks Hooks,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := idProvider.IDFromBase64(r.PathValue("appID"))
		if err != nil {
			render.EncodeResponse(w, http.StatusPreconditionFailed, render.ErrorResponse{Details: "invalid id"})
			return
		}
		appToEdit, err := app.Load(id.ToPath())
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()), slog.String("path", id.String()))
			render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to find the app"})
			return
		}

		var appEditRequest appbook.AppEditRequest
		var editRequest EditRequest

		if err := json.NewDecoder(r.Body).Decode(&editRequest); err != nil {
			slog.Error("Unable to decode the request body", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: "invalid request"})
			return
		}
		switch {
		case id.IsRelease():
			if editRequest.Description != nil || editRequest.Icon != nil || editRequest.Name != nil {
				render.EncodeResponse(w, http.StatusForbidden, render.ErrorResponse{Details: "you can patch just the default field for a release"})
				return
			}
			appEditRequest = appbook.AppEditRequest{
				Default: editRequest.Default,
			}
		case id.IsExample():
			if editRequest.Description != nil || editRequest.Icon != nil || editRequest.Name != nil {
				render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: "you can patch just the default field for example apps"})
				return
			}
			appEditRequest = appbook.AppEditRequest{
				Default: editRequest.Default,
			}
		default:
			appEditRequest = appbook.AppEditRequest{
				Default:     editRequest.Default,
				Name:        editRequest.Name,
				Icon:        editRequest.Icon,
				Description: editRequest.Description,
			}
		}
		err = editApp(r.Context(), hooks, appEditRequest, &appToEdit, cfg)
		if err != nil {
			switch {
			case errors.Is(err, app.ErrInvalidApp):
				slog.Error("Unable to edit the app 1", slog.String("error", err.Error()))
				render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: err.Error()})
			case errors.Is(err, appbook.ErrAppRunning):
				render.EncodeResponse(w, http.StatusConflict, render.ErrorResponse{Details: "stop the app before renaming it"})
			case errors.Is(err, appbook.ErrAppAlreadyExists):
				slog.Error("The name is already in use.", slog.String("error", err.Error()))
				render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{
					Details: fmt.Sprintf("the name %q is already in use", *editRequest.Name),
				})
			default:
				slog.Error("Unable to edit the app ", slog.String("error", err.Error()))
				render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to edit the app"})
			}
			return
		}

		res, err := appbook.AppDetails(r.Context(), appToEdit, hooks.detailsStatus(appToEdit), bricksIndex, idProvider, cfg)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to find the app"})
			return
		}
		render.EncodeResponse(w, http.StatusOK, res)
	}
}

// editApp validates the request before the hook, so that a bad name stays 400 when the hook
// cannot run. A running app cannot be renamed.
func editApp(ctx context.Context, hooks Hooks, req appbook.AppEditRequest, a *app.ArduinoApp, cfg config.Configuration) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if req.Name != nil {
		if err := hooks.CheckAppNotRunning(ctx, *a); err != nil {
			return err
		}
	}
	return appbook.EditApp(req, a, cfg)
}

// detailsStatus is the status of a in its details.
func (h Hooks) detailsStatus(a app.ArduinoApp) func(context.Context) (map[string]appbook.Status, error) {
	return func(ctx context.Context) (map[string]appbook.Status, error) {
		return map[string]appbook.Status{a.FullPath.String(): h.AppStatus(ctx, a)}, nil
	}
}
