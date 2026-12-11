// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package brick

import (
	"context"
	"strings"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/tablestyle"
)

func newBricksListCmd(cfg config.Configuration, version string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all available bricks",
		Long:  "List all available bricks: the built-in ones and those installed from the bricks index.",
		Run: func(cmd *cobra.Command, args []string) {
			bricksListHandler(cmd.Context(), cfg, version)
		},
	}
}

func bricksListHandler(ctx context.Context, cfg config.Configuration, version string) {
	loadRemoteIndex(ctx, cfg, version)
	plat := servicelocator.GetPlatform()
	res := servicelocator.GetBrickService().List(plat)
	feedback.PrintResult(brickListResult{BrickListResult: res})
}

type brickListResult struct {
	bricks.BrickListResult
}

func (r brickListResult) String() string {
	if len(r.Bricks) == 0 {
		return "No bricks found."
	}
	t := table.NewWriter()
	t.SetStyle(tablestyle.CustomCleanStyle)
	t.AppendHeader(table.Row{"ID", "NAME", "AUTHOR", "SOURCE", "INSTALLED", "LATEST"})

	for _, brick := range r.Bricks {
		installed, latest := versionsColumns(brick)
		t.AppendRow(table.Row{
			brick.ID,
			brick.Name,
			brick.Author,
			brick.Source,
			installed,
			latest,
		})
	}
	return t.Render()
}

// versionsColumns returns the installed versions of the brick, or "-" if none, and the latest one.
// Built-in bricks have no versions: both are empty.
func versionsColumns(brick bricks.BrickListItem) (installed, latest string) {
	if brick.Source.IsBuiltIn() {
		return "", ""
	}
	var versions []string
	for _, v := range brick.Versions {
		if v.Installed {
			versions = append(versions, v.Version)
		}
	}
	// An orphan brick is no longer in the index: it has no latest version.
	if len(brick.Versions) > 0 && !brick.Orphan {
		latest = brick.Versions[0].Version
	}
	if len(versions) == 0 {
		return "-", latest
	}
	installed = strings.Join(versions, ", ")
	if brick.Orphan {
		installed += " (orphan)"
	}
	return installed, latest
}

func (r brickListResult) Data() any {
	return r
}
