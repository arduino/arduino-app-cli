// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
	"github.com/arduino/arduino-app-cli/internal/render"
)

type AppListResponse struct {
	Apps       []appbook.AppInfo       `json:"apps" description:"List of applications"`
	BrokenApps []appbook.BrokenAppInfo `json:"broken_apps,omitempty" description:"List of applications that are broken and couldn't be parsed"`
}

func HandleAppList(
	idProvider *appid.Provider,
	bricksLoader *bricksindex.Loader,
	cfg config.Configuration,
	platform platform.Platform,
	appsStatus func(context.Context) (map[string]appbook.Status, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		queryParams := r.URL.Query()

		showExamples, showApps, showOnlyDefault, showReleases := true, true, false, true
		if filter := queryParams.Get("filter"); filter != "" {
			filters := strings.Split(strings.TrimSpace(filter), ",")
			showExamples = slices.Contains(filters, "examples")
			showOnlyDefault = slices.Contains(filters, "default")
			showApps = slices.Contains(filters, "apps")
			showReleases = slices.Contains(filters, "releases")
		}

		var statusFilter appbook.Status
		if status := queryParams.Get("status"); status != "" {
			status, err := appbook.ParseStatus(status)
			if err != nil {
				render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: "invalid status filter"})
				return
			}
			statusFilter = status
		}

		res, err := appbook.ListApps(appbook.ListAppRequest{
			ShowApps:        showApps,
			ShowExamples:    showExamples,
			ShowReleases:    showReleases,
			ShowOnlyDefault: showOnlyDefault,
		}, idProvider, bricksLoader.Load(), cfg, platform)
		if err != nil {
			slog.Error("Unable to parse the app.yaml", slog.String("error", err.Error()))
			render.EncodeResponse(w, http.StatusInternalServerError, render.ErrorResponse{Details: "unable to find the app"})

			return
		}

		statusByPath, err := appsStatus(r.Context())
		if err != nil {
			slog.Error("unable to get running app", slog.String("error", err.Error()))
		}
		appbook.SetStatus(res.Apps, statusByPath)
		if statusFilter != "" {
			res.Apps = slices.DeleteFunc(res.Apps, func(a appbook.AppInfo) bool { return a.Status != statusFilter })
		}
		render.EncodeResponse(w, http.StatusOK, AppListResponse{Apps: res.Apps, BrokenApps: res.BrokenApps})
	}
}
