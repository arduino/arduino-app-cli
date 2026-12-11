// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package brick

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/completion"
	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func newBricksDetailsCmd(cfg config.Configuration) *cobra.Command {
	return &cobra.Command{
		Use:   "details",
		Short: "Details of a specific brick",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			bricksDetailsHandler(cmd.Context(), args[0], cfg)
		},
		ValidArgsFunction: completion.BrickIDsWithFilterFunc(func(bricks.BrickListItem) bool { return true }),
	}
}

func bricksDetailsHandler(ctx context.Context, id string, cfg config.Configuration) {
	res, err := servicelocator.GetBrickService().BricksDetails(ctx, id, servicelocator.GetAppIDProvider(),
		cfg, servicelocator.GetPlatform())
	if err != nil {
		if errors.Is(err, bricks.ErrBrickNotFound) {
			feedback.Fatal(err.Error(), feedback.ErrBadArgument)
		} else {
			feedback.Fatal(err.Error(), feedback.ErrGeneric)
		}
	}

	feedback.PrintResult(brickDetailsResult{
		BrickDetailsResult: res,
	})
}

type brickDetailsResult struct {
	BrickDetailsResult bricks.BrickDetailsResult
}

func (r brickDetailsResult) String() string {
	b := &strings.Builder{}

	b.WriteString("Name:        " + r.BrickDetailsResult.Name + "\n")
	b.WriteString("ID:          " + r.BrickDetailsResult.ID + "\n")
	b.WriteString("Author:      " + r.BrickDetailsResult.Author + "\n")
	b.WriteString("Category:    " + r.BrickDetailsResult.Category + "\n")
	b.WriteString("Source:      " + string(r.BrickDetailsResult.Source) + "\n")
	if r.BrickDetailsResult.License != "" {
		b.WriteString("License:     " + r.BrickDetailsResult.License + "\n")
	}
	if r.BrickDetailsResult.RepoURL != "" {
		b.WriteString("Repository:  " + r.BrickDetailsResult.RepoURL + "\n")
	}
	if !r.BrickDetailsResult.Source.IsBuiltIn() {
		b.WriteString("Versions:    " + formatVersions(r.BrickDetailsResult.Versions) + "\n")
		if r.BrickDetailsResult.Orphan {
			b.WriteString("Orphan:      no longer in the bricks index\n")
		}
	}
	b.WriteString("\nDescription:\n" + r.BrickDetailsResult.Description + "\n")

	if len(r.BrickDetailsResult.Variables) > 0 {
		b.WriteString("\nVariables:\n")
		for name, variable := range r.BrickDetailsResult.Variables {
			fmt.Fprintf(b, "  - %s (default: '%s', required: %t)\n", name, variable.DefaultValue, variable.Required)
		}
	}

	if r.BrickDetailsResult.Readme != "" {
		b.WriteString("\n--- README ---\n")
		b.WriteString(r.BrickDetailsResult.Readme)
	}

	return b.String()
}

func (r brickDetailsResult) Data() any {
	return r.BrickDetailsResult
}

// formatVersions lists the versions from the newest, marking the installed ones.
func formatVersions(versions []bricks.BrickVersion) string {
	res := make([]string, len(versions))
	for i, v := range versions {
		res[i] = v.Version
		if v.Installed {
			res[i] += " (installed)"
		}
	}
	return strings.Join(res, ", ")
}
