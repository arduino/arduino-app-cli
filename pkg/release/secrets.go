// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package release

import (
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
)

const (
	appDescriptorFileName      = "src/app.yaml"
	frozenBricksConfigFileName = "prebuild/frozen-bricks-config.yaml"
	localBricksDir             = "src/bricks/"
	brickConfigFileName        = "brick_config.yaml"
)

// ReleaseSecret represents a brick secret.
type ReleaseSecret struct {
	BrickID     string `json:"brick_id" yaml:"brick_id"`
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// brickConfig is the part of a brick definition that declares its variables.
type brickConfig struct {
	ID        string `yaml:"id"`
	Variables []struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		Secret      bool   `yaml:"secret"`
	} `yaml:"variables"`
}

// ReadReleaseSecrets returns the secrets of the bricks the app of a release archive uses,
// in the order of the bricks in app.yaml. It reads the whole archive.
func ReadReleaseSecrets(archive *paths.Path) ([]ReleaseSecret, error) {
	return readArchive(archive, ReadReleaseSecretsFromReader)
}

// ReadReleaseSecretsFromReader is ReadReleaseSecrets from an already-open gzip-compressed
// tar stream instead of a path on disk.
func ReadReleaseSecretsFromReader(r io.Reader) ([]ReleaseSecret, error) {
	var foundManifest, foundApp bool
	var appBricks []string
	// The definitions by source. The app's own bricks come first, as on the board.
	var localBricks, frozenBricks, builtInBricks []brickConfig

	err := walkRelease(r, func(name string, content io.Reader) (bool, error) {
		switch {
		case name == ReleaseManifestFileName:
			foundManifest = true
		case name == appDescriptorFileName:
			bricks, err := readAppBricks(content)
			if err != nil {
				return false, fmt.Errorf("cannot read %s: %w", appDescriptorFileName, err)
			}
			appBricks, foundApp = bricks, true
		case name == BricksListFileName:
			bricks, err := readBricksFile(content)
			if err != nil {
				return false, fmt.Errorf("cannot read %s: %w", BricksListFileName, err)
			}
			builtInBricks = bricks
		case name == frozenBricksConfigFileName:
			bricks, err := readBricksFile(content)
			if err != nil {
				return false, fmt.Errorf("cannot read %s: %w", frozenBricksConfigFileName, err)
			}
			frozenBricks = bricks
		case strings.HasPrefix(name, localBricksDir) && path.Base(name) == brickConfigFileName:
			var brick brickConfig
			if err := yaml.NewDecoder(content).Decode(&brick); err != nil {
				return false, fmt.Errorf("cannot read %s: %w", name, err)
			}
			localBricks = append(localBricks, brick)
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if !foundManifest {
		return nil, errors.New("no release manifest, it is not a release")
	}
	if !foundApp {
		return nil, fmt.Errorf("it carries no %s", appDescriptorFileName)
	}

	definitions := make(map[string]brickConfig)
	for _, bricks := range [][]brickConfig{builtInBricks, frozenBricks, localBricks} {
		for _, brick := range bricks {
			definitions[brick.ID] = brick
		}
	}

	secrets := []ReleaseSecret{}
	for _, id := range appBricks {
		for _, variable := range definitions[id].Variables {
			if variable.Secret {
				secrets = append(secrets, ReleaseSecret{BrickID: id, Name: variable.Name, Description: variable.Description})
			}
		}
	}
	return secrets, nil
}

// readAppBricks returns the ids of the bricks in app.yaml.
func readAppBricks(content io.Reader) ([]string, error) {
	var descriptor struct {
		Bricks []any `yaml:"bricks"`
	}
	if err := yaml.NewDecoder(content).Decode(&descriptor); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, err
	}

	ids := make([]string, 0, len(descriptor.Bricks))
	for _, item := range descriptor.Bricks {
		switch brick := item.(type) {
		case string:
			ids = append(ids, brick)
		case map[string]any:
			if len(brick) != 1 {
				return nil, fmt.Errorf("invalid brick item: expected a single brick id, got %d", len(brick))
			}
			for id := range brick {
				ids = append(ids, id)
			}
		default:
			return nil, fmt.Errorf("invalid brick item: %v", item)
		}
	}
	return ids, nil
}

// readBricksFile reads a list of brick definitions in yaml format.
func readBricksFile(content io.Reader) ([]brickConfig, error) {
	var file struct {
		Bricks []brickConfig `yaml:"bricks"`
	}
	if err := yaml.NewDecoder(content).Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return file.Bricks, nil
}
