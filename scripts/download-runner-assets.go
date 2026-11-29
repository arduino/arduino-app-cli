// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// Command download-runner-assets downloads the python runner's static assets into the
// given destination directory. It is a thin CLI wrapper around the internal/runnerassets
// package, meant for use from the Taskfile/CI without building the full arduino-app-cli
// binary first.
//
// Usage: go run ./scripts/download-runner-assets.go <dest>
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/arduino/go-paths-helper"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/runnerassets"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "Usage: go run ./scripts/download-runner-assets.go <dest>\n")
		os.Exit(1)
	}
	dest := paths.New(os.Args[1])

	fmt.Printf("Downloading runner assets version %s into %s...\n", config.RunnerVersion, dest)
	if err := runnerassets.NewDownloader().Download(context.Background(), config.RunnerVersion, dest); err != nil {
		fmt.Fprintf(os.Stderr, "failed to download runner assets: %s\n", err)
		os.Exit(1)
	}
	fmt.Printf("Runner assets successfully downloaded to %s.\n", dest)
}
