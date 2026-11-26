// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package brick

import (
	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricks"
	"github.com/arduino/arduino-app-cli/internal/tablestyle"
)

func newBricksListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all available bricks",
		Long:  "List all available bricks: the built-in ones and those installed from the bricks index.",
		Run: func(cmd *cobra.Command, args []string) {
			bricksListHandler()
		},
	}
}

func bricksListHandler() {
	plat := servicelocator.GetPlatform()
	res := servicelocator.GetBrickService().List("", plat)
	feedback.PrintResult(brickListResult{BrickListResult: res})
}

type brickListResult struct {
	bricks.BrickListResult
}

func (r brickListResult) String() string {
	t := table.NewWriter()
	t.SetStyle(tablestyle.CustomCleanStyle)
	t.AppendHeader(table.Row{"ID", "VERSION", "NAME", "AUTHOR", "STATUS"})

	for _, brick := range r.Bricks {
		t.AppendRow(table.Row{
			brick.ID,
			brick.Version,
			brick.Name,
			brick.Author,
			brick.Status,
		})
	}
	return t.Render()
}

func (r brickListResult) Data() any {
	return r
}
