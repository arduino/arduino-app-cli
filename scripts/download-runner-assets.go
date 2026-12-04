// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

//go:build ignore

// Command download-runner-assets downloads the python runner's static assets (docs,
// examples, compose templates, ...) bundled in the arduino/app-bricks-py release wheel,
// the same ones `task download-runner-assets` fetches with the `gh` CLI. This fetches the
// wheel straight from its release download URL, so it needs no external tool besides a
// network connection.
//
// Usage: go run ./scripts/download-runner-assets.go <dest>
package main

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/arduino/go-paths-helper"
	"go.bug.st/downloader/v3"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
)

const (
	owner = "arduino"
	repo  = "app-bricks-py"

	// staticPrefix is where the wheel ships the assets, relative to its root.
	staticPrefix = "arduino/app_bricks/static/"

	// maxExtractedFileSize for assets
	maxExtractedFileSize = 5 << 20 // 5MiB
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintf(os.Stderr, "Usage: go run ./scripts/download-runner-assets.go <dest>\n")
		os.Exit(1)
	}
	dest := paths.New(os.Args[1])

	fmt.Printf("Downloading runner assets version %s into %s...\n", config.RunnerVersion, dest)
	if err := downloadRunnerAssets(context.Background(), config.RunnerVersion, dest); err != nil {
		fmt.Fprintf(os.Stderr, "failed to download runner assets: %s\n", err)
		os.Exit(1)
	}
	fmt.Printf("Runner assets successfully downloaded to %s.\n", dest)
}

// downloadRunnerAssets fetches the wheel of the given runner version and extracts its
// static assets into dest/<version>, wiping that version's own directory.
func downloadRunnerAssets(ctx context.Context, version string, dest *paths.Path) error {
	wheelName := fmt.Sprintf("arduino_app_bricks-%s-py3-none-any.whl", version)
	url := fmt.Sprintf("https://github.com/%s/%s/releases/download/%s/%s", owner, repo, pathEscapeTag("bricks/"+version), wheelName)

	// Downloaded to a temp file, not buffered in memory: go.bug.st/downloader streams it
	// to disk and extractStatic reads it back as a zip from there.
	wheelFile, err := os.CreateTemp("", "runnerassets-*.whl")
	if err != nil {
		return fmt.Errorf("cannot create a temporary file: %w", err)
	}
	wheelPath := wheelFile.Name()
	_ = wheelFile.Close()
	defer os.Remove(wheelPath)

	downloaderConfig := downloader.GetDefaultConfig()
	downloaderConfig.InactivityTimeout = 30 * time.Second
	if err := downloader.DownloadWithConfig(ctx, wheelPath, url, downloaderConfig); err != nil {
		return fmt.Errorf("cannot download %s: %w", wheelName, err)
	}

	versionDir := dest.Join(version)
	if err := versionDir.RemoveAll(); err != nil {
		return fmt.Errorf("cannot clean up %s: %w", versionDir, err)
	}
	if err := extractStatic(wheelPath, versionDir); err != nil {
		return fmt.Errorf("cannot extract %s: %w", wheelName, err)
	}
	return nil
}

// pathEscapeTag percent-encodes the tag's slash as %2F, so "bricks/0.13.2" lands in the
// URL as the single path segment GitHub expects for a tag, not as two segments naming a
// release "bricks" followed by a stray "0.13.2" path component.
func pathEscapeTag(tag string) string {
	return strings.ReplaceAll(tag, "/", "%2F")
}

// extractStatic unzips the arduino/app_bricks/static/ folder of the wheel into dest.
func extractStatic(wheelPath string, dest *paths.Path) error {
	zipReader, err := zip.OpenReader(wheelPath)
	if err != nil {
		return fmt.Errorf("not a valid wheel: %w", err)
	}
	defer zipReader.Close()

	var extracted int
	for _, file := range zipReader.File {
		relPath, ok := strings.CutPrefix(file.Name, staticPrefix)
		if !ok || relPath == "" {
			continue
		}

		target := dest.Join(relPath)
		if file.FileInfo().IsDir() {
			if err := target.MkdirAll(); err != nil {
				return err
			}
			continue
		}

		if err := target.Parent().MkdirAll(); err != nil {
			return err
		}
		if err := copyZipFile(file, target); err != nil {
			return err
		}
		extracted++
	}

	if extracted == 0 {
		return fmt.Errorf("the wheel has no %s folder", staticPrefix)
	}
	return nil
}

func copyZipFile(file *zip.File, target *paths.Path) error {
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer src.Close()

	out, err := os.OpenFile(target.String(), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, file.Mode())
	if err != nil {
		return err
	}
	defer out.Close()

	// The +1 lets written exceed maxExtractedFileSize by one, so going over it is
	// detected instead of silently truncating the file at the limit.
	written, err := io.Copy(out, io.LimitReader(src, maxExtractedFileSize+1))
	if err != nil {
		return err
	}
	if written > maxExtractedFileSize {
		return fmt.Errorf("%s is larger than the %d bytes limit", file.Name, maxExtractedFileSize)
	}
	return out.Close()
}
