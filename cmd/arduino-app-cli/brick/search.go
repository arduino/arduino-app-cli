// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package brick

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/arduino/arduino-app-cli/cmd/arduino-app-cli/internal/servicelocator"
	"github.com/arduino/arduino-app-cli/cmd/feedback"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

func newSearchCmd(cfg config.Configuration, version string) *cobra.Command {
	return &cobra.Command{
		Use:     "search [keywords...]",
		Short:   "Search bricks in the bricks index",
		Long:    "Search bricks in the bricks index. Without keywords, all the bricks are listed.",
		Example: "  arduino-app-cli brick search camera usb",
		Args:    cobra.ArbitraryArgs,
		Run: func(cmd *cobra.Command, args []string) {
			searchHandler(cmd.Context(), args, cfg, version)
		},
	}
}

func searchHandler(ctx context.Context, keywords []string, cfg config.Configuration, version string) {
	index := loadRemoteIndex(ctx, cfg, version)
	platform := servicelocator.GetPlatform()
	res := searchResult{Bricks: []searchItem{}}
	for _, brick := range index.SearchRemote(strings.Join(keywords, " "), platform) {
		item := searchItem{
			ID:          brick.ID,
			Namespace:   brick.Namespace,
			Author:      brick.Author,
			Name:        brick.Name,
			Description: brick.Description,
			RepoURL:     brick.RepoURL,
			License:     brick.License,
			Latest:      brick.Latest(platform).Version.String(),
		}
		for _, release := range brick.SupportedReleases(platform) {
			item.Versions = append(item.Versions, release.Version.String())
		}
		res.Bricks = append(res.Bricks, item)
	}
	feedback.PrintResult(res)
}

// searchItem is a brick, with the versions of its releases that support the board.
type searchItem struct {
	ID          string   `json:"id"`
	Namespace   string   `json:"namespace"`
	Author      string   `json:"author"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	RepoURL     string   `json:"repo_url,omitempty"`
	License     string   `json:"license,omitempty"`
	Latest      string   `json:"latest"`
	Versions    []string `json:"versions"`
}

type searchResult struct {
	Bricks []searchItem `json:"bricks"`
}

func (r searchResult) String() string {
	if len(r.Bricks) == 0 {
		return "No bricks matching your search."
	}

	var out strings.Builder
	for _, b := range r.Bricks {
		fmt.Fprintf(&out, "ID: %s\n", b.ID)
		fmt.Fprintf(&out, "  Name: %s\n", b.Name)
		fmt.Fprintf(&out, "  Author: %s\n", b.Author)
		if b.License != "" {
			fmt.Fprintf(&out, "  License: %s\n", b.License)
		}
		if b.RepoURL != "" {
			fmt.Fprintf(&out, "  Repository: %s\n", b.RepoURL)
		}
		fmt.Fprintf(&out, "  Latest: %s\n", b.Latest)
		fmt.Fprintf(&out, "  Description: %s\n", b.Description)
		fmt.Fprintf(&out, "  Versions: %s\n", strings.Join(b.Versions, ", "))
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func (r searchResult) Data() any {
	return r
}
