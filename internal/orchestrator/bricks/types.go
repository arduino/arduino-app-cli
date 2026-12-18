// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"slices"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
)

type BrickListResult struct {
	Bricks []BrickListItem `json:"bricks"`
}

type BrickListItem struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Author       string             `json:"author,omitempty"`
	Description  string             `json:"description"`
	Category     string             `json:"category"`
	RequireModel bool               `json:"require_model"`
	Source       bricksindex.Source `json:"source"`
	Namespace    string             `json:"namespace,omitempty"`
	// Orphan is true for an installed brick of the remote index that is no longer in the index.
	// It is omitted when false, so it is never set for built-in bricks.
	Orphan  bool   `json:"orphan,omitempty"`
	RepoURL string `json:"repo_url,omitempty"`
	License string `json:"license,omitempty"`
	// Versions are set only for the bricks of the remote index.
	Versions []BrickVersion `json:"versions,omitempty"`
}

// IsInstalled reports whether the brick can be used: builtin, local, or with at least one version installed.
func (b BrickListItem) IsInstalled() bool {
	return b.Source.IsBuiltIn() || b.Source.IsLocal() || slices.ContainsFunc(b.Versions, func(v BrickVersion) bool { return v.Installed })
}

// BrickVersion is a version of a brick of the remote index that supports the board: installed,
// in the index, or both. The versions of a brick are sorted from the newest, so the first is the latest.
type BrickVersion = bricksindex.BrickVersion

type AppBrickInstancesResult struct {
	BrickInstances []AppBrickInstanceListItem `json:"bricks"`
}

type AppBrickInstanceListItem struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	Author           string                `json:"author,omitempty"`
	Namespace        string                `json:"namespace,omitempty"`
	Description      string                `json:"description"`
	Category         string                `json:"category"`
	RepoURL          string                `json:"repo_url,omitempty"`
	License          string                `json:"license,omitempty"`
	Status           string                `json:"status"`
	Source           bricksindex.Source    `json:"source,omitempty"`
	Version          string                `json:"version,omitempty"`
	Variables        map[string]string     `json:"variables,omitempty" description:"Deprecated: use config_variables instead. This field is kept for backward compatibility."`
	ConfigVariables  []BrickConfigVariable `json:"config_variables,omitempty"`
	RequireModel     bool                  `json:"require_model"`
	ModelID          string                `json:"model,omitempty"`
	CompatibleModels []AIModel             `json:"compatible_models" deprecated:"true" description:"Deprecated: always empty on the app bricks list; use the per-brick details endpoint instead."`
}

// AppBrickInstanceDetails is the single-brick counterpart of AppBrickInstanceListItem: it
// adds the fields a container run makes too expensive to compute for every brick in a list.
type AppBrickInstanceDetails struct {
	ID               string                `json:"id"`
	Name             string                `json:"name"`
	Author           string                `json:"author,omitempty"`
	Namespace        string                `json:"namespace,omitempty"`
	Description      string                `json:"description"`
	Category         string                `json:"category"`
	RepoURL          string                `json:"repo_url,omitempty"`
	License          string                `json:"license,omitempty"`
	Status           string                `json:"status"`
	Source           bricksindex.Source    `json:"source,omitempty"`
	Version          string                `json:"version,omitempty"`
	Variables        map[string]string     `json:"variables,omitempty" description:"Deprecated: use config_variables instead. This field is kept for backward compatibility."`
	ConfigVariables  []BrickConfigVariable `json:"config_variables,omitempty"`
	RequireModel     bool                  `json:"require_model"`
	ModelID          string                `json:"model,omitempty"`
	CompatibleModels []AIModel             `json:"compatible_models"`
	Readme           string                `json:"readme"`
}

// AIModel names a model a brick can use. The plain id stays in app.yaml.
type AIModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description" description:"Deprecated: This field is kept for backward compatibility."`
}
type BrickConfigVariable struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

type BrickVariable struct {
	DefaultValue string `json:"default_value,omitempty"`
	Description  string `json:"description,omitempty"`
	Required     bool   `json:"required"`
}

type CodeExample struct {
	Path        string `json:"path"`
	EncodedID   string `json:"encoded_id,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

type AppReference struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"`
	// Version is the version of the brick the app pins, empty if it uses the latest installed one.
	Version string `json:"version,omitempty" description:"The version of the brick the app pins, empty if it uses the latest installed one."`
}

type LocalBrickRenameResult struct {
	ID string `json:"id"`
}

type BrickDetailsResult struct {
	ID                        string                   `json:"id"`
	Name                      string                   `json:"name"`
	Author                    string                   `json:"author,omitempty"`
	Description               string                   `json:"description"`
	Category                  string                   `json:"category"`
	RequireModel              bool                     `json:"require_model"`
	Variables                 map[string]BrickVariable `json:"variables,omitempty" description:"Deprecated: use config_variables instead. This field is kept for backward compatibility."`
	Readme                    string                   `json:"readme"`
	ApiDocsPath               string                   `json:"api_docs_path"`
	CodeExamples              []CodeExample            `json:"code_examples"`
	UsedByApps                []AppReference           `json:"used_by_apps"`
	CompatibleModels          []AIModel                `json:"compatible_models"`
	ConfigVariables           []BrickConfigVariable    `json:"config_variables"`
	AIFrameworksCompatibility []string                 `json:"ai_frameworks_compatibility,omitempty"`
	Source                    bricksindex.Source       `json:"source"`
	Namespace                 string                   `json:"namespace,omitempty"`
	Orphan                    bool                     `json:"orphan,omitempty"`
	ReadmeURL                 string                   `json:"readme_url,omitempty"`
	RepoURL                   string                   `json:"repo_url,omitempty"`
	License                   string                   `json:"license,omitempty"`
	Versions                  []BrickVersion           `json:"versions,omitempty"`
}
