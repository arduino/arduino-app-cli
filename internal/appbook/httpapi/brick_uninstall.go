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
// or, without it, every installed version. uninstall replaces the removal of the brick folders,
// such as to check first that no running app uses the brick (bricksindex.ErrBrickInUse) and to
// remove its container images after, reported to warn. A nil uninstall only removes the folders.
func HandleUninstallBrick(
	cfg config.Configuration,
	bricksIndex *bricksindex.BricksIndex,
	uninstall func(ctx context.Context, id string, version *semver.Version, warn func(string)) (bricksindex.UninstallResult, error),
) http.HandlerFunc {
	if uninstall == nil {
		uninstall = func(_ context.Context, id string, version *semver.Version, _ func(string)) (bricksindex.UninstallResult, error) {
			return bricksindex.Uninstall(cfg.BricksDir(), id, version)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("brickID")
		if err := bricksindex.ValidateBrickID(id); err != nil {
			render.EncodeResponse(w, http.StatusBadRequest, render.ErrorResponse{Details: err.Error()})
			return
		}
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
		res, err := uninstall(r.Context(), id, version, func(msg string) { warnings = append(warnings, msg) })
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
