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

	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/appbook"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/render"
)

// BrickUninstallResponse is the response of a brick uninstall.
type BrickUninstallResponse struct {
	ID       string   `json:"id" description:"The id of the uninstalled brick." example:"acme:camera" required:"true"`
	Versions []string `json:"versions" description:"The uninstalled versions." example:"[\"1.0.0\",\"1.1.0\"]" required:"true"`
	Warnings []string `json:"warnings" description:"The container images of the brick that could not be removed, and why. The brick is uninstalled anyway." required:"true"`
}

// BrickUninstallErrorResponse is the response of a brick uninstall that failed. The versions
// removed before the failure are gone, and the client has to know.
type BrickUninstallErrorResponse struct {
	Details  string   `json:"details"`
	Versions []string `json:"versions" description:"The versions uninstalled before the failure." example:"[\"1.0.0\"]" required:"true"`
}

// HandleUninstallBrick uninstalls a third-party brick: the version of the version query parameter
// or, without it, every installed version. A brick that checkNotInUse rejects stays; the images of
// the installed versions are read first, and given to removeImages with the versions uninstalled.
// Both report to warn.
func HandleUninstallBrick(
	cfg config.Configuration,
	bricksLoader *bricksindex.Loader,
	checkNotInUse func(ctx context.Context, id string, version *semver.Version) error,
	removeImages func(ctx context.Context, imagesByVersion map[string][]string, uninstalled []string, warn func(string)),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("brickID")
		if err := bricksindex.ValidateBrickID(id); err != nil {
			render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: err.Error()})
			return
		}
		bricksIndex := bricksLoader.Load()
		if bricksIndex.IsBuiltIn(id) {
			render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: fmt.Sprintf("the brick %s is built-in and cannot be uninstalled", id)})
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

		warnings := []string{}
		warn := func(msg string) { warnings = append(warnings, msg) }
		var res bricksindex.UninstallResult
		var images map[string][]string
		err := checkNotInUse(r.Context(), id, version)
		if err == nil {
			images, err = appbook.InstalledBrickImages(cfg, bricksIndex, id, version, warn)
		}
		if err == nil {
			res, err = bricksindex.Uninstall(cfg.BricksDir(), id, version)
			removeImages(r.Context(), images, res.Versions, warn)
		}
		if errors.Is(err, bricksindex.ErrBrickInUse) {
			render.EncodeResponse(w, http.StatusConflict, render.ErrorResponse{Details: err.Error()})
			return
		}
		if err != nil {
			slog.Error("unable to uninstall brick", "brick", id, "uninstalled", res.Versions, "error", err)
			versions := res.Versions
			if versions == nil {
				versions = []string{}
			}
			render.EncodeResponse(w, http.StatusInternalServerError, BrickUninstallErrorResponse{
				Details:  err.Error(),
				Versions: versions,
			})
			return
		}
		if len(res.Versions) == 0 {
			ref := id
			if version != nil {
				ref += "@" + version.String()
			}
			render.EncodeResponse(w, http.StatusNotFound, render.ErrorResponse{Details: fmt.Sprintf("the brick %s is not installed", ref)})
			return
		}
		render.EncodeResponse(w, http.StatusOK, BrickUninstallResponse{ID: id, Versions: res.Versions, Warnings: warnings})
	}
}
