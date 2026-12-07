// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"

	emoji "github.com/Andrew-M-C/go.emoji"
	"github.com/arduino/go-paths-helper"
	"github.com/goccy/go-yaml"
)

type Brick struct {
	ID        string            `yaml:"-"` // Ignores this field, to be handled manually
	Version   string            `yaml:"version,omitempty"`
	Model     string            `yaml:"model,omitempty"`
	Variables map[string]string `yaml:"variables,omitempty"`
	Devices   []string          `yaml:"devices,omitempty"`
}

type AppDescriptor struct {
	Name        string  `yaml:"name"`
	Description string  `yaml:"description"`
	Ports       []int   `yaml:"ports"`
	Bricks      []Brick `yaml:"bricks"`
	Icon        string  `yaml:"icon,omitempty"`
	// Deprecated: Use the RequiredDevices section defined per Brick instead.
	RequiredDevices []string `yaml:"required_devices,omitempty"`
}

func (md Brick) MarshalYAML() ([]byte, error) {
	if md.Model == "" && md.Version == "" && len(md.Variables) == 0 && len(md.Devices) == 0 {
		return []byte(md.ID), nil
	}

	type brickAlias Brick // bypasses MarshalYAML for the inner value
	return yaml.Marshal(map[string]brickAlias{md.ID: brickAlias(md)})
}

// Reference returns the brick as the CLI writes it: the id, followed by the version
// after '@' when the brick is pinned.
func (md Brick) Reference() string {
	if md.Version == "" {
		return md.ID
	}
	return md.ID + "@" + md.Version
}

func (md *Brick) UnmarshalYAML(data []byte) error {
	// check if string
	var s string
	if err := yaml.Unmarshal(data, &s); err == nil {
		md.ID = s
		return nil
	}

	// if not a string, try with Brick
	type brickAlias Brick // avoid recursion calls to Brick.UnmarshalYAML
	m := map[string]brickAlias{}
	if err := yaml.Unmarshal(data, &m); err != nil {
		return err
	}

	keys := slices.Collect(maps.Keys(m))
	if len(keys) == 0 {
		return errors.New("invalid brick item: missing the brick id")
	}
	if len(keys) > 1 {
		return fmt.Errorf("invalid brick item: multiple brick ids: %v. Expect single key", keys)
	}

	id := keys[0]
	alias := m[keys[0]]

	*md = Brick(alias)
	md.ID = id
	return nil
}

// ParseDescriptorFile reads an app file
func ParseDescriptorFile(file *paths.Path) (AppDescriptor, error) {
	f, err := file.Open()
	if err != nil {
		return AppDescriptor{}, fmt.Errorf("cannot open file: %w", err)
	}
	defer f.Close()
	descriptor := AppDescriptor{}
	if err := yaml.NewDecoder(f).Decode(&descriptor); err != nil {
		// FIXME: probably we don't want to accept empty app.yaml files.
		if errors.Is(err, io.EOF) {
			return descriptor, nil
		}
		return AppDescriptor{}, fmt.Errorf("cannot decode descriptor: %w", err)
	}

	return descriptor, descriptor.IsValid()
}

func (a *AppDescriptor) IsValid() error {
	var allErrors error
	if a.Icon != "" {
		if !isSingleEmoji(a.Icon) {
			allErrors = errors.Join(allErrors, fmt.Errorf("icon %q is not a valid single emoji", a.Icon))
		}
	}
	return allErrors
}

func isSingleEmoji(s string) bool {
	emojis := 0
	for it := emoji.IterateChars(s); it.Next(); {
		if !it.CurrentIsEmoji() {
			return false
		}
		// Skip variation selectors (0xFE00-0xFE0F)
		if it.Current() >= "\uFE00" && it.Current() <= "\uFE0F" {
			continue
		}
		emojis++
	}
	return emojis == 1
}
