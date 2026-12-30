// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// Package release reads a release archive.
package release

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
)

const (
	ReleaseArchiveExt       = ".ard"
	ReleaseManifestFileName = "release.yaml"
	BricksListFileName      = "prebuild/bricks-list.yaml"
	ModelsListFileName      = "prebuild/models-list.yaml"
)

// ReleaseManifest is what the archive states of itself: what a board needs to list a
// release and to gate its install. app.Release reads the part that marks an app.
type ReleaseManifest struct {
	Schema       int    `yaml:"schema"`
	Name         string `yaml:"name"`
	ReleaseLabel string `yaml:"release_label,omitempty"`
	Icon         string `yaml:"icon,omitempty"`
	Target       string `yaml:"target"`
	// CreatedAt is when the build ran, UTC.
	CreatedAt time.Time `yaml:"created_at"`
	Notes     string    `yaml:"notes,omitempty"`
	Libraries []string  `yaml:"libraries,omitempty"`

	bricks []ReleaseBrick
	models []ReleaseModel
}

type ReleaseBrick struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name,omitempty"`
	Category string `yaml:"category,omitempty"`
}

type ReleaseModel struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name,omitempty"`
}

// ReadReleaseManifest reads the manifest, the bricks list and the models list of a
// release archive in a single pass
func ReadReleaseManifest(archive *paths.Path) (ReleaseManifest, error) {
	return readArchive(archive, ReadReleaseManifestFromReader)
}

// ReadReleaseManifestFromReader reads the manifest, the bricks list and the models list of
// a release archive in a single pass, exactly like ReadReleaseManifest, but from an
// already-open gzip-compressed tar stream instead of a path on disk.
func ReadReleaseManifestFromReader(r io.Reader) (ReleaseManifest, error) {
	var manifest ReleaseManifest
	// bricksList mirrors prebuild/bricks-list.yaml: a flat list of bricks.
	var bricksList struct {
		Bricks []ReleaseBrick `yaml:"bricks"`
	}
	// modelsList mirrors prebuild/models-list.yaml: each model is a single-entry map keyed by its id.
	var modelsList struct {
		Models []map[string]ReleaseModel `yaml:"models"`
	}
	var foundManifest, foundBricks, foundModels bool

	// The build writes these files first, so the walk stops before the rest of the archive.
	err := walkRelease(r, func(name string, content io.Reader) (bool, error) {
		switch name {
		case ReleaseManifestFileName:
			if err := yaml.NewDecoder(content).Decode(&manifest); err != nil {
				return false, fmt.Errorf("cannot read the release manifest: %w", err)
			}
			foundManifest = true
		case BricksListFileName:
			if err := yaml.NewDecoder(content).Decode(&bricksList); err != nil {
				return false, fmt.Errorf("cannot read %s: %w", BricksListFileName, err)
			}
			foundBricks = true
		case ModelsListFileName:
			if err := yaml.NewDecoder(content).Decode(&modelsList); err != nil {
				return false, fmt.Errorf("cannot read %s: %w", ModelsListFileName, err)
			}
			foundModels = true
		}
		return !foundManifest || !foundBricks || !foundModels, nil
	})
	if err != nil {
		return ReleaseManifest{}, err
	}
	if !foundManifest {
		return ReleaseManifest{}, errors.New("no release manifest, it is not a release")
	}
	if manifest.Name == "" {
		return ReleaseManifest{}, errors.New("its release manifest states no name")
	}
	if manifest.Target == "" {
		return ReleaseManifest{}, errors.New("its release manifest states no target")
	}
	if manifest.Schema == 0 {
		return ReleaseManifest{}, errors.New("its release manifest states no schema")
	}
	if manifest.CreatedAt.IsZero() {
		return ReleaseManifest{}, errors.New("its release manifest states no created_at")
	}

	manifest.bricks = bricksList.Bricks

	manifest.models = make([]ReleaseModel, 0, len(modelsList.Models))
	for _, entry := range modelsList.Models {
		for id, model := range entry {
			model.ID = id
			manifest.models = append(manifest.models, model)
		}
	}

	return manifest, nil
}

func (r ReleaseManifest) GetBricksInfo() []ReleaseBrick {
	return r.bricks
}

func (r ReleaseManifest) GetModelInfo() []ReleaseModel {
	return r.models
}

// readArchive opens the release archive found at path and reads it with read.
func readArchive[T any](archive *paths.Path, read func(io.Reader) (T, error)) (T, error) {
	var zero T
	if ext := archive.Ext(); ext != ReleaseArchiveExt {
		return zero, fmt.Errorf("%s is not a release archive: expected %q", archive.Base(), ReleaseArchiveExt)
	}

	file, err := archive.Open()
	if err != nil {
		return zero, fmt.Errorf("cannot open %s: %w", archive, err)
	}
	defer file.Close()

	result, err := read(file)
	if err != nil {
		return zero, fmt.Errorf("%s: %w", archive.Base(), err)
	}
	return result, nil
}

// walkRelease calls visit for each entry of a gzip-compressed release archive, with the name
// of the entry relative to the release folder. The walk stops when visit returns false.
func walkRelease(r io.Reader, visit func(name string, content io.Reader) (bool, error)) error {
	gzipReader, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("is not a release archive: %w", err)
	}
	defer gzipReader.Close()

	var releaseName string
	tarReader := tar.NewReader(gzipReader)
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot read tar entry: %w", err)
		}

		name := path.Clean(filepath.ToSlash(header.Name))
		root, name, _ := strings.Cut(name, "/")
		if releaseName == "" {
			releaseName = root
		}
		if root != releaseName || root == "" || root == "." || root == ".." {
			return errors.New("is not rooted at a single release folder")
		}

		more, err := visit(name, tarReader)
		if err != nil || !more {
			return err
		}
	}
}
