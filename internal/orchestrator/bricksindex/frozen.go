// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"

	"github.com/arduino/arduino-app-cli/internal/platform"
)

// frozenBricksConfigFileName is the file where a release freezes the configs of the bricks from
// the bricks index it is pinned to. The built-in ones are in the bricks list (see NewLoader).
const frozenBricksConfigFileName = "frozen-bricks-config.yaml"

// frozenBrick is the config of a brick from the bricks index, as a release freezes it: as the
// brick declares it, in the version the release is pinned to.
type frozenBrick struct {
	Brick   `yaml:",inline"`
	Version string `yaml:"version"`
}

type frozenBricksConfig struct {
	Bricks []frozenBrick `yaml:"bricks"`
}

// WriteFrozenBricksConfig writes into dir the configs of the bricks installed from the bricks
// index, each with the version it is installed in, as LoadRelease reads them back.
func WriteFrozenBricksConfig(dir *paths.Path, bricks []Brick) error {
	config := frozenBricksConfig{Bricks: make([]frozenBrick, 0, len(bricks))}
	for _, brick := range bricks {
		if !brick.Source.IsIndex() {
			return fmt.Errorf("brick %q is not installed from the bricks index", brick.ID)
		}
		config.Bricks = append(config.Bricks, frozenBrick{Brick: brick, Version: brick.Version()})
	}
	data, err := yaml.Marshal(config)
	if err != nil {
		return err
	}
	return dir.Join(frozenBricksConfigFileName).WriteFile(data)
}

// frozenBricksIndexFileName is the file where a release freezes the part of the bricks index it
// installs its bricks from: each brick it is pinned to, with only the release it is pinned to.
const frozenBricksIndexFileName = "frozen-bricks-index.json"

// WriteFrozenBricksIndex writes the index into dir, as LoadFrozenBricksIndex reads it back.
func WriteFrozenBricksIndex(dir *paths.Path, index *RemoteIndex) error {
	frozen := RemoteIndex{Bricks: index.bricks()}
	if frozen.Bricks == nil {
		frozen.Bricks = []RemoteBrick{}
	}
	data, err := json.MarshalIndent(frozen, "", "  ")
	if err != nil {
		return err
	}
	return dir.Join(frozenBricksIndexFileName).WriteFile(data)
}

// LoadFrozenBricksIndex reads the index a release froze in dir. It is validated as a downloaded
// index is, but its signature is not verified: it is trusted as the release that ships it is.
func LoadFrozenBricksIndex(dir *paths.Path) (*RemoteIndex, error) {
	data, err := dir.Join(frozenBricksIndexFileName).ReadFile()
	if err != nil {
		return nil, fmt.Errorf("reading the frozen bricks index: %w", err)
	}
	return parseRemoteIndex(data)
}

// LoadRelease reads the bricks a release froze in dir: the built-in ones of the bricks list,
// and the configs of the ones from the bricks index.
func LoadRelease(platform platform.Platform, dir, bricksDir *paths.Path) (*BricksIndex, error) {
	loader, err := NewLoader(platform, dir, bricksDir)
	if err != nil {
		return nil, err
	}
	configs, err := loadFrozenBricks(platform, dir)
	if err != nil {
		return nil, err
	}
	index := loader.Load()
	index.frozenBricks = configs
	return index, nil
}

// loadFrozenBricks reads the configs frozen in dir. A missing file is a release without bricks
// from the bricks index.
func loadFrozenBricks(platform platform.Platform, dir *paths.Path) ([]Brick, error) {
	file := dir.Join(frozenBricksConfigFileName)
	data, err := file.ReadFile()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var config frozenBricksConfig
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", frozenBricksConfigFileName, err)
	}

	var bricks []Brick
	for _, frozen := range config.Bricks {
		brick := frozen.Brick
		namespace, _, err := splitBrickID(brick.ID)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %w", frozenBricksConfigFileName, err)
		}
		if _, err := ParseBrickVersion(frozen.Version); err != nil {
			return nil, fmt.Errorf("invalid %s: brick %q: %w", frozenBricksConfigFileName, brick.ID, err)
		}
		brick.Source = Index
		brick.Namespace = namespace
		brick.Versions = []BrickVersion{{Version: frozen.Version}}
		brick.resolveModel(platform)
		if brick.SupportsBoard(platform) {
			bricks = append(bricks, brick)
		}
	}
	return bricks, nil
}
