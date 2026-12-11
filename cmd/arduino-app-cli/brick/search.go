// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package brick

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func newSearchCmd(cfg config.Configuration, version string) *cobra.Command {
	return &cobra.Command{
		Use:     "search [keywords...]",
		Short:   "Search bricks",
		Long:    "Search bricks matching all the keywords. Without keywords, all the bricks are listed.",
		Example: "  arduino-app-cli brick search camera usb",
		Args:    cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			searchHandler(cmd.Context(), args, cfg, version)
		},
	}
}

func searchHandler(ctx context.Context, keywords []string, cfg config.Configuration, version string) {
	loadRemoteIndex(ctx, cfg, version)
	res := servicelocator.GetBrickService().Search(strings.Join(keywords, " "), servicelocator.GetPlatform())
	feedback.PrintResult(brickListResult{BrickListResult: res})
}
