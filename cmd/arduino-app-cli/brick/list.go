// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package brick

import (
	"strings"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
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
	bricksIndex := servicelocator.GetBricksIndex()
	res := brickListResult{Bricks: bricksIndex.ListBricks(), installedVersions: map[string][]string{}}
	for _, brick := range res.Bricks {
		res.installedVersions[brick.ID] = bricksIndex.InstalledVersions(brick.ID)
	}
	feedback.PrintResult(res)
}

type brickListResult struct {
	Bricks            []bricksindex.Brick
	installedVersions map[string][]string
}

func (r brickListResult) String() string {
	t := table.NewWriter()
	t.SetStyle(tablestyle.CustomCleanStyle)
	t.AppendHeader(table.Row{"ID", "NAME", "AUTHOR", "VERSIONS"})

	for _, brick := range r.Bricks {
		t.AppendRow(table.Row{
			brick.ID,
			brick.Name,
			brick.Author,
			versionsColumns(brick, r.installedVersions[brick.ID]),
		})
	}
	return t.Render()
}

// versionsColumns returns the installed versions of the brick or "builtin".
func versionsColumns(brick bricksindex.Brick, installedVersions []string) string {
	if brick.Source.IsBuiltIn() {
		return "builtin"
	}
	return strings.Join(installedVersions, ", ")
}

func (r brickListResult) Data() any {
	return r
}
