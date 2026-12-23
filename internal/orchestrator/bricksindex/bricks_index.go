// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricksindex

import (
	"cmp"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/composefile"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/peripherals"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

type BricksIndex struct {
	BuiltInBricks []Brick
	AppBricks     []Brick

	// frozenBricks are configs of bricks from the bricks index, each in a single version
	frozenBricks []Brick
	installed    []Brick
	remote       []RemoteBrick

	// installedDir is the folder the installed bricks were read from, nil if they are not included.
	installedDir *paths.Path
	platform     platform.Platform
}

type Source string

const (
	BuiltIn Source = "builtin"
	Local   Source = "local"
	Index   Source = "index"
)

// IsBuiltIn reports whether the brick ships with the cli.
func (s Source) IsBuiltIn() bool { return s == BuiltIn }

// IsLocal reports whether the brick is one of an app.
func (s Source) IsLocal() bool { return s == Local }

// IsIndex reports whether the brick comes from the remote bricks index.
func (s Source) IsIndex() bool { return s == Index }

func (s Source) AllowedSources() []Source {
	return []Source{BuiltIn, Local, Index}
}

// WithAppBricks returns a copy of the index that includes the bricks of an app.
func (b *BricksIndex) WithAppBricks(bricks []Brick) *BricksIndex {
	c := *b
	c.AppBricks = bricks
	return &c
}

// InstalledDir is the folder the installed bricks were read from, nil if they are not included.
func (b *BricksIndex) InstalledDir() *paths.Path {
	return b.installedDir
}

func (b *BricksIndex) FindBrickByID(id string) (*Brick, bool) {
	searchFunc := func(brick Brick) bool {
		return brick.ID == id
	}
	if idx := slices.IndexFunc(b.AppBricks, searchFunc); idx != -1 {
		return &b.AppBricks[idx], true
	}
	if idx := slices.IndexFunc(b.BuiltInBricks, searchFunc); idx != -1 {
		return &b.BuiltInBricks[idx], true
	}
	if brick, found := b.findInstalledBrick(id); found {
		return &brick, true
	}
	return nil, false
}

// IsLocal reports whether the brick is one of the app.
func (b *BricksIndex) IsLocal(id string) bool {
	return slices.ContainsFunc(b.AppBricks, func(brick Brick) bool { return brick.ID == id })
}

// IsBuiltIn reports whether the brick ships with the cli.
func (b *BricksIndex) IsBuiltIn(id string) bool {
	return slices.ContainsFunc(b.BuiltInBricks, func(brick Brick) bool { return brick.ID == id })
}

// IsFromIndex reports whether the brick is from the bricks index, that is neither one of the
// app nor built-in.
func (b *BricksIndex) IsFromIndex(id string) bool {
	return !b.IsLocal(id) && !b.IsBuiltIn(id)
}

var ErrInvalidAppBrick = errors.New("invalid brick")

// CheckAppBrick checks that an app can use the brick with the given id, pinned to version if it
// is not empty, and returns its definition.
// A third-party brick is returned only if already installed, otherwise only its id and version are checked.
func (b *BricksIndex) CheckAppBrick(id, version string) (*Brick, error) {
	if b.IsLocal(id) || b.IsBuiltIn(id) {
		if version != "" {
			return nil, fmt.Errorf("%w: %s is not installed from the bricks index, it cannot be pinned to a version", ErrInvalidAppBrick, id)
		}
		brick, _ := b.FindBrickByID(id)
		return brick, nil
	}

	if err := ValidateBrickID(id); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAppBrick, err)
	}
	if version != "" {
		if _, err := ParseBrickVersion(version); err != nil {
			return nil, fmt.Errorf("%w: invalid version %q for %s: %v", ErrInvalidAppBrick, version, id, err)
		}
	}
	brick, _ := b.FindBrick(id, version)
	return brick, nil
}

type AppBrickStatus string

const (
	AppBrickInstalled    AppBrickStatus = "installed"
	AppBrickNotInstalled AppBrickStatus = "not_installed"
	AppBrickNotFound     AppBrickStatus = "not_found"
)

// FindAppBrick returns the definition of a brick of an app, in the version the app pins it to,
// and its status. The definition is nil if the status is AppBrickNotFound: a brick from the
// bricks index that is not installed has a definition only in a release, which froze it.
func (b *BricksIndex) FindAppBrick(id, version string) (*Brick, AppBrickStatus) {
	brick, err := b.CheckAppBrick(id, version)
	if err != nil || brick == nil {
		return nil, AppBrickNotFound
	}
	// The definition a release froze is found whether the board installed the brick or not.
	if brick.Source.IsIndex() && !b.IsInstalled(id, version) {
		return brick, AppBrickNotInstalled
	}
	return brick, AppBrickInstalled
}

// BrickInfo is an entry of the catalog: the definition of a brick, if found locally (built-in,
// the app's or installed), and its entry in the remote bricks index, if any.
type BrickInfo struct {
	Brick    *Brick
	Remote   *RemoteBrick
	Versions []BrickVersion
	Orphan   bool
}

// ID returns the id of a brick that is found locally or in the remote bricks index.
func (i BrickInfo) ID() string {
	if i.Brick != nil {
		return i.Brick.ID
	}
	return i.Remote.ID
}

// Source returns the source of the definition, Index for a brick found only in the remote bricks index.
func (i BrickInfo) Source() Source {
	if i.Brick != nil {
		return i.Brick.Source
	}
	return Index
}

// Name returns the name of a brick that is found, of its definition if it is found locally.
func (i BrickInfo) Name() string {
	if i.Brick != nil {
		return i.Brick.Name
	}
	return i.Remote.Name
}

// Catalog returns the bricks of ListBricks and the bricks of the remote bricks index that are not
// listed, that contain every word of query, ignoring case, sorted by name. A brick installed from
// the remote bricks index matches on its own fields and on the ones of its entry in the index.
// The remote bricks must have a release that supports platform.
func (b *BricksIndex) Catalog(query string, platform platform.Platform) []BrickInfo {
	res := []BrickInfo{}
	listed := make(map[string]bool)
	for _, brick := range b.ListBricks() {
		listed[brick.ID] = true
		info := b.localInfo(brick, platform)
		fields := []string{brick.ID, brick.Name, brick.Namespace, brick.Author, brick.Description}
		if r := info.Remote; r != nil {
			fields = append(fields, r.ID, r.Name, r.Namespace, r.Author, r.Description)
		}
		if MatchesQuery(query, fields...) {
			res = append(res, info)
		}
	}
	for _, remote := range b.SearchRemote(query, platform) {
		if !listed[remote.ID] {
			res = append(res, remoteInfo(remote, platform))
		}
	}
	slices.SortFunc(res, func(a, b BrickInfo) int {
		return cmp.Or(strings.Compare(a.Name(), b.Name()), strings.Compare(a.ID(), b.ID()))
	})
	return res
}

// CatalogBrick returns the brick of Catalog with the given id, if any.
func (b *BricksIndex) CatalogBrick(id string, platform platform.Platform) (BrickInfo, bool) {
	if brick, found := b.FindBrickByID(id); found {
		return b.localInfo(*brick, platform), true
	}
	remote, err := b.FindRemoteBrick(id)
	if err != nil || remote.Latest(platform) == nil {
		return BrickInfo{}, false
	}
	return remoteInfo(remote, platform), true
}

// ResolveAppBrick returns a brick of an app, in the version the app pins it to, as FindAppBrick.
// If it is not found locally, it returns its entry in the remote bricks index with status
// AppBrickNotInstalled, or AppBrickNotFound if it is not there either.
func (b *BricksIndex) ResolveAppBrick(id, version string) (*Brick, *RemoteBrick, AppBrickStatus) {
	brick, status := b.FindAppBrick(id, version)
	if status != AppBrickNotFound {
		return brick, nil, status
	}
	remote, err := b.FindRemoteBrick(id)
	if err != nil {
		return nil, nil, AppBrickNotFound
	}
	return nil, remote, AppBrickNotInstalled
}

// localInfo returns the info of a brick found locally. A brick installed from the remote bricks
// index has its entry in it, its versions and the orphan flag.
func (b *BricksIndex) localInfo(brick Brick, platform platform.Platform) BrickInfo {
	info := BrickInfo{Brick: &brick}
	if !brick.Source.IsIndex() {
		return info
	}
	var releases []*RemoteRelease
	if remote, err := b.FindRemoteBrick(brick.ID); err == nil {
		info.Remote = remote
		releases = remote.SupportedReleases(platform)
	}
	info.Orphan = b.IsOrphan(brick)
	info.Versions = mergeVersions(b.InstalledVersions(brick.ID), releases)
	return info
}

// remoteInfo returns the info of a brick of the remote bricks index that is not installed: its
// versions are the releases for the board, from the newest.
func remoteInfo(remote *RemoteBrick, platform platform.Platform) BrickInfo {
	return BrickInfo{Remote: remote, Versions: mergeVersions(nil, remote.SupportedReleases(platform))}
}

// mergeVersions merges the installed versions and the releases in the index for the board, sorted
// from the newest. A version in both lists keeps the spelling and the size of the release.
// Installed versions that are not valid are skipped. releases are nil if the brick is not in the index.
func mergeVersions(installed []string, released []*RemoteRelease) []BrickVersion {
	versionsCatalog := make([]BrickVersion, len(released))
	for i, release := range released {
		versionsCatalog[i] = BrickVersion{Version: release.Version.String(), Size: release.Size}
	}

	for _, v := range installed {
		version, err := semver.Parse(v)
		if err != nil {
			continue
		}
		isVersionInstalled := func(r BrickVersion) bool { return semver.MustParse(r.Version).Equal(version) }
		if i := slices.IndexFunc(versionsCatalog, isVersionInstalled); i != -1 {
			versionsCatalog[i].Installed = true
		} else {
			versionsCatalog = append(versionsCatalog, BrickVersion{Version: v, Installed: true, Orphan: true})
		}
	}
	slices.SortFunc(versionsCatalog, func(a, b BrickVersion) int {
		return semver.MustParse(b.Version).CompareTo(semver.MustParse(a.Version))
	})
	return versionsCatalog
}

// ListBricks returns the bricks of the app, the built-in ones and the installed ones, sorted by name.
// TODO: use iterator instead of returning a slice
func (b *BricksIndex) ListBricks() []Brick {
	bricks := slices.Concat(b.AppBricks, b.BuiltInBricks)
	for _, installed := range b.installedBricks() {
		// Skip an installed brick when an app brick or a built-in brick has the same id.
		if !slices.ContainsFunc(bricks, func(brick Brick) bool { return brick.ID == installed.ID }) {
			bricks = append(bricks, installed)
		}
	}
	slices.SortFunc(bricks, func(a, b Brick) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return bricks
}

// Search returns the bricks of ListBricks that contain every word of query, ignoring case.
func (b *BricksIndex) Search(query string) []Brick {
	return slices.DeleteFunc(b.ListBricks(), func(brick Brick) bool {
		return !MatchesQuery(query, brick.ID, brick.Name, brick.Namespace, brick.Author, brick.Description)
	})
}

// FindBrick returns the brick with the given id in the given version. Without a version, it is
// FindBrickByID; with a version, the brick is looked up among the frozen configs, and then among
// the installed bricks, and an installed one is found only if that version is installed and
// supports the board. A frozen config is found whether the brick is installed or not, with the
// files of the installed copy if it is. The bricks of the app and the built-in ones come first
// and have a single version: an installed copy never takes their place.
func (b *BricksIndex) FindBrick(id, version string) (*Brick, bool) {
	if version == "" {
		return b.FindBrickByID(id)
	}
	if !b.IsFromIndex(id) {
		return nil, false
	}
	v, err := semver.Parse(version)
	if err != nil {
		return nil, false
	}
	if frozen, found := b.findFrozenBrick(id, v); found {
		brick := b.withInstalledFiles(frozen)
		return &brick, true
	}
	return b.findInstalledVersion(id, v)
}

// IsInstalled reports whether the brick is installed from the bricks index in the given
// version that supports the board or, without a version, in any version that supports it.
// Unlike FindBrick, the frozen configs do not count: they come without files.
func (b *BricksIndex) IsInstalled(id, version string) bool {
	if version == "" {
		_, found := b.findInstalledBrick(id)
		return found
	}
	v, err := semver.Parse(version)
	if err != nil {
		return false
	}
	_, found := b.findInstalledVersion(id, v)
	return found
}

// findFrozenBrick returns the frozen config of the brick in the given version.
func (b *BricksIndex) findFrozenBrick(id string, v *semver.Version) (Brick, bool) {
	idx := slices.IndexFunc(b.frozenBricks, func(brick Brick) bool {
		frozen, err := semver.Parse(brick.Version)
		return brick.ID == id && err == nil && frozen.Equal(v)
	})
	if idx == -1 {
		return Brick{}, false
	}
	return b.frozenBricks[idx], true
}

// withInstalledFiles returns the config a release froze with the files of the brick, if the
// version it is pinned to is installed. The config is the frozen one even if the installed
// copy declares another: the release runs as the app it was built from.
func (b *BricksIndex) withInstalledFiles(frozen Brick) Brick {
	v, err := semver.Parse(frozen.Version)
	if err != nil {
		return frozen
	}
	installed, found := b.findInstalledVersion(frozen.ID, v)
	if !found {
		return frozen
	}
	frozen.FullPath = installed.FullPath
	frozen.ComposeFile = installed.ComposeFile
	frozen.ReadmeFile = installed.ReadmeFile
	frozen.ExamplesPath = installed.ExamplesPath
	frozen.DocsAPIPath = installed.DocsAPIPath
	frozen.containerPorts = installed.containerPorts
	return frozen
}

// installedBricks returns the installed bricks that support the board, sorted by id.
func (b *BricksIndex) installedBricks() []Brick {
	var res []Brick
	for i, installed := range b.installed {
		if i > 0 && b.installed[i-1].ID == installed.ID {
			continue
		}
		if brick, found := b.findInstalledBrick(installed.ID); found {
			res = append(res, brick)
		}
	}
	return res
}

// AllInstalledBricks returns every installed version of every installed brick, whatever the
// boards it supports, sorted by id and version. Versions that are not valid installed bricks are skipped.
func (b *BricksIndex) AllInstalledBricks() []Brick {
	return slices.Clone(b.installed)
}

// findInstalledBrick returns the latest installed version of the brick that supports the board.
func (b *BricksIndex) findInstalledBrick(id string) (Brick, bool) {
	for _, brick := range slices.Backward(b.installed) {
		if brick.ID == id && brick.SupportsBoard(b.platform) {
			return brick, true
		}
	}
	return Brick{}, false
}

// InstalledVersions returns the installed versions of the brick that support the board, from the newest.
func (b *BricksIndex) InstalledVersions(id string) []string {
	var res []string
	for _, brick := range slices.Backward(b.installed) {
		if brick.ID == id && brick.SupportsBoard(b.platform) {
			res = append(res, brick.Version)
		}
	}
	return res
}

// findInstalledVersion returns the installed brick in the given version, if it supports the board.
// The version is compared as semver: 1.2 is the version installed in the folder 1.2.0.
func (b *BricksIndex) findInstalledVersion(id string, v *semver.Version) (*Brick, bool) {
	for _, brick := range b.installed {
		if brick.ID != id {
			continue
		}
		if installed, err := semver.Parse(brick.Version); err != nil || !installed.Equal(v) {
			continue
		}
		if !brick.SupportsBoard(b.platform) {
			return nil, false
		}
		return &brick, true
	}
	return nil, false
}

// BrickVersion is a version of a brick, installed or released in the remote bricks index.
type BrickVersion struct {
	Version   string `json:"version"`
	Installed bool   `json:"installed"`
	// Size is the size in bytes of the release archive in the index, 0 if the version is not in it.
	Size int64 `json:"size,omitempty"`
	// Orphan reports whether the version is installed but no longer released in the index.
	Orphan bool `json:"orphan"`
}

type BrickVariable struct {
	Name         string `yaml:"name"`
	DefaultValue string `yaml:"default_value"`
	Description  string `yaml:"description,omitempty"`
	Hidden       bool   `yaml:"hidden"`
	Secret       bool   `yaml:"secret"`
}

type ModelsBoard struct {
	Platform string `yaml:"platform"`
	Model    string `yaml:"model"`
}

func (v BrickVariable) IsRequired() bool {
	return v.DefaultValue == ""
}

type RequiresServices []RequiresService

type RequiresService struct {
	ID   string                `yaml:"id"`
	When *RequiresServiceMatch `yaml:"when,omitempty"`
}

type RequiresServiceMatch struct {
	// A glob on the model id, where "*" is the only wildcard.
	Model *string `yaml:"model,omitempty"`
}

func (r *RequiresServices) UnmarshalYAML(node ast.Node) error {
	seq, ok := node.(*ast.SequenceNode)
	if !ok {
		return fmt.Errorf("requires_services: expected a sequence, got %s", node.Type())
	}
	*r = make(RequiresServices, 0, len(seq.Values))
	for _, item := range seq.Values {
		switch item.Type() {
		case ast.StringType:
			// Plain string form: "- arduino:genie_audio"
			*r = append(*r, RequiresService{ID: item.(*ast.StringNode).Value})
		case ast.MappingType:
			// Struct form: "- id: arduino:genie\n  when:\n    model: genie:*"
			var svc RequiresService
			if err := yaml.Unmarshal([]byte(item.String()), &svc); err != nil {
				return fmt.Errorf("requires_services: failed to unmarshal service entry: %w", err)
			}
			*r = append(*r, svc)
		default:
			return fmt.Errorf("requires_services: unexpected node type %s", item.Type())
		}
	}
	return nil
}

type Brick struct {
	ID                          string                    `yaml:"id"`
	Name                        string                    `yaml:"name"`
	Author                      string                    `yaml:"author,omitempty"`
	Description                 string                    `yaml:"description"`
	SupportedBoards             []string                  `yaml:"supported_boards,omitempty"`
	Category                    string                    `yaml:"category,omitempty"`
	RepoURL                     string                    `yaml:"brick_repo,omitempty"`
	License                     string                    `yaml:"license,omitempty"`
	RequiresDisplay             string                    `yaml:"requires_display,omitempty"`
	Variables                   []BrickVariable           `yaml:"variables,omitempty"`
	Ports                       []string                  `yaml:"ports,omitempty"`
	ModelName                   string                    `yaml:"model_name,omitempty"`
	ModelByBoard                []ModelsBoard             `yaml:"model_by_boards,omitempty"`
	AIFrameworksCompatibility   []string                  `yaml:"ai_frameworks_compatibility,omitempty"`
	MountDevicesIntoContainer   bool                      `yaml:"mount_devices_into_container,omitempty"`
	RequiredDevices             []peripherals.DeviceClass `yaml:"required_devices,omitempty"`
	RequiresServices            RequiresServices          `yaml:"requires_services,omitempty"`
	ModelConfigurationVariables []string                  `yaml:"model_configuration_variables,omitempty"`

	Source    Source `yaml:"-"`
	Namespace string `yaml:"-"`
	Version   string `yaml:"-"`

	FullPath     *paths.Path `yaml:"-"`
	ComposeFile  *paths.Path `yaml:"-"` // brick_compose.yaml file path, optional
	ReadmeFile   *paths.Path `yaml:"-"` // README.md file path, optional
	ExamplesPath *paths.Path `yaml:"-"` // code examples folder path, optional
	DocsAPIPath  *paths.Path `yaml:"-"` // API docs file path, optional
	RequireModel bool        `yaml:"-"`

	containerPorts []string `yaml:"-"` // Ports extracted from the compose file, optional
}

func (b Brick) GetComposeFile() (*paths.Path, bool) {
	if b.ComposeFile == nil || b.ComposeFile.NotExist() {
		return nil, false
	}
	return b.ComposeFile, true
}

// ComposeImages returns the images of the compose file of the brick, if it has one.
func (b Brick) ComposeImages() ([]string, error) {
	composeFile, ok := b.GetComposeFile()
	if !ok {
		return nil, nil
	}
	images, err := composefile.Images(composeFile)
	if err != nil {
		return nil, fmt.Errorf("invalid compose file of the brick %s: %w", b.ID, err)
	}
	return images, nil
}

func (b Brick) GetVariable(name string) (BrickVariable, bool) {
	idx := slices.IndexFunc(b.Variables, func(variable BrickVariable) bool {
		return variable.Name == name
	})
	if idx == -1 {
		return BrickVariable{}, false
	}
	return b.Variables[idx], true
}

func (b Brick) GetReadmeFile() (string, error) {
	if b.ReadmeFile == nil || b.ReadmeFile.NotExist() {
		return "", fmt.Errorf("README.md not found for brick %s", b.ID)
	}
	content, err := os.ReadFile(b.ReadmeFile.String())
	if err != nil {
		return "", fmt.Errorf("cannot read README.md for brick %s: %w", b.ID, err)
	}
	return string(content), nil
}

func (b Brick) GetApiDocPath() (*paths.Path, bool) {
	if b.DocsAPIPath == nil || b.DocsAPIPath.NotExist() {
		return nil, false
	}
	return b.DocsAPIPath, true
}

func (b Brick) GetDefaultVariables() iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, v := range b.Variables {
			if !yield(v.Name, v.DefaultValue) {
				return
			}
		}
	}
}

func (b Brick) GetPorts() []string {
	ports := make([]string, 0, len(b.Ports)+len(b.containerPorts))
	ports = append(ports, b.Ports...)
	ports = append(ports, b.containerPorts...)
	slices.Sort(ports)
	return slices.Compact(ports)
}

// IsAIBrick reports whether the brick needs an AI model on the given platform.
func (b Brick) IsAIBrick(platform platform.Platform) bool {
	for _, mb := range b.ModelByBoard {
		if mb.Platform == platform.BoardName && mb.Model != "" {
			return true
		}
	}
	return b.ModelName != ""
}

type BrickInstance struct {
	Model string
}

// GetMatchingService returns the list of service IDs required by the brick for the given instance.
// It evaluates any conditional constraints (e.g. model pattern matching) defined in each RequiresService entry.
//
// A service with no "when" condition is always included. A service with "when.model" is included
// only when the instance model matches the pattern (e.g. "genie:*" matches "genie:mini", "genie:pro").
func (b Brick) GetMatchingService(brick BrickInstance) ([]string, error) {
	services := make([]string, 0, len(b.RequiresServices))
	for _, r := range b.RequiresServices {
		if r.When == nil {
			services = append(services, r.ID)
			continue
		}
		if r.When.Model == nil {
			services = append(services, r.ID)
			continue
		}
		if ok, err := matchString(*r.When.Model, brick.Model); err != nil {
			return services, fmt.Errorf("invalid pattern in requires_services.when.model: %w", err)
		} else if ok {
			services = append(services, r.ID)
		}
	}
	return services, nil
}

// matchString is a glob match of pattern against s, with "*" as the only wildcard. Unlike
// path.Match, "*" matches "/" too, which a model id can contain.
func matchString(pattern, s string) (bool, error) {
	if strings.ContainsAny(pattern, `?[]\`) {
		return false, fmt.Errorf(`%q: "*" is the only wildcard`, pattern)
	}

	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s, nil
	}

	// The part before the first "*" and the one after the last are anchored to the ends.
	first := parts[0]
	last := parts[len(parts)-1]
	if !strings.HasPrefix(s, first) || !strings.HasSuffix(s, last) {
		return false, nil
	}

	rest := s[len(first):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i == -1 {
			return false, nil
		}
		rest = rest[i+len(part):]
	}

	// The two anchors must not share characters: "a*a" does not match "a".
	return len(rest) >= len(last), nil
}

type YamlBricksIndex struct {
	Bricks []Brick `yaml:"bricks"`
}

const bricksListFileName = "bricks-list.yaml"

// WriteBricksList writes the bricks into dir as the bricks list NewLoader reads back.
func WriteBricksList(dir *paths.Path, bricks []Brick) error {
	data, err := yaml.Marshal(YamlBricksIndex{Bricks: bricks})
	if err != nil {
		return err
	}
	return dir.Join(bricksListFileName).WriteFile(data)
}

// SupportsBoard reports whether the brick can run on the board of the platform.
func (b Brick) SupportsBoard(platform platform.Platform) bool {
	return supportsBoard(b.SupportedBoards, platform)
}

// applyPlatform sets the fields of the brick that depend on the platform. composeDir is
// the folder holding its compose files.
func (b *Brick) applyPlatform(platform platform.Platform, composeDir *paths.Path) {
	b.resolveModel(platform)

	// Load main compose file and, if present, platform-specific compose files
	var (
		baseCompose     = composeDir.Join("brick_compose.yaml")
		specificCompose = composeDir.Join(fmt.Sprintf("brick_compose.%s.yaml", platform.BoardName))
	)
	if platform.BoardName != "" && specificCompose.Exist() {
		b.ComposeFile = specificCompose
	} else if baseCompose.Exist() {
		b.ComposeFile = baseCompose
	}

	// Extract ports from the compose file if it exists
	if composeFile, ok := b.GetComposeFile(); ok {
		if ports, err := composefile.ExtractPorts(composeFile); err == nil {
			b.containerPorts = ports
		} else {
			slog.Warn("cannot extract ports from compose file, skipping", "brick_id", b.ID, "error", err)
		}
	}
}

// resolveModel sets the fields of the brick about its model that depend on the platform.
func (b *Brick) resolveModel(platform platform.Platform) {
	b.RequireModel = b.IsAIBrick(platform)

	// Resolve the board-specific model name, if any.
	if platform.BoardName != "" {
		idx := slices.IndexFunc(b.ModelByBoard, func(mb ModelsBoard) bool {
			return mb.Platform == platform.BoardName
		})
		if idx != -1 {
			b.ModelName = b.ModelByBoard[idx].Model
		}
	}
}

// supportsBoard reports whether a brick with the given supported boards can be used on the board
// current board.
func supportsBoard(supportedBoards []string, platform platform.Platform) bool {
	return platform.BoardName == "" ||
		len(supportedBoards) == 0 ||
		slices.Contains(supportedBoards, platform.BoardName)
}

func ParseBrickID(brickID string) (namespace, name string, err error) {
	namespace, brickName, ok := strings.Cut(brickID, ":")
	if !ok {
		return "", "", errors.New("invalid ID")
	}
	return namespace, brickName, nil
}

// MatchesQuery reports whether every word of query is contained in the fields, ignoring case.
// An empty query matches everything.
func MatchesQuery(query string, fields ...string) bool {
	text := strings.ToLower(strings.Join(fields, " "))
	for _, term := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return true
}

// WithRemote returns a copy of the index whose remote bricks index has the given bricks.
func (b *BricksIndex) WithRemote(bricks []RemoteBrick) *BricksIndex {
	c := *b
	c.remote = bricks
	return &c
}

// HasRemoteIndex reports whether the index has a remote bricks index: not if it was never
// downloaded, cannot be read or is empty.
func (b *BricksIndex) HasRemoteIndex() bool {
	return len(b.remote) > 0
}

// IsOrphan reports whether a brick installed from the remote bricks index is no longer in it.
// Without a remote bricks index to compare with, no brick is an orphan.
func (b *BricksIndex) IsOrphan(brick Brick) bool {
	if !b.HasRemoteIndex() {
		return false
	}
	return !slices.ContainsFunc(b.remote, func(r RemoteBrick) bool { return r.ID == brick.ID })
}

// RemoteBrick is a brick in the bricks index, with its releases.
type RemoteBrick struct {
	ID          string          `json:"id"`
	Namespace   string          `json:"namespace"`
	Author      string          `json:"author"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	RepoURL     string          `json:"brick_repo,omitempty"`
	License     string          `json:"license,omitempty"`
	Releases    []RemoteRelease `json:"releases"`
}

// RemoteRelease is a release of a brick in the bricks index.
type RemoteRelease struct {
	Version *semver.Version `json:"version"`
	URL     string          `json:"url"`
	// Hash is the SHA-256 of the archive, in hex.
	Hash string `json:"hash"`
	Size int64  `json:"size"`
	// ReadmeURL is the web page of the README of the release, optional.
	ReadmeURL string `json:"readme_url,omitempty"`
	// SupportedBoards is empty when the release supports every board.
	SupportedBoards []string `json:"supported_boards,omitempty"`
}

// SupportsBoard reports whether the release can be used on the board of platform.
func (r RemoteRelease) SupportsBoard(platform platform.Platform) bool {
	return supportsBoard(r.SupportedBoards, platform)
}

// FindRemoteBrick returns the brick of the remote bricks index with the given id.
func (b *BricksIndex) FindRemoteBrick(id string) (*RemoteBrick, error) {
	for i := range b.remote {
		if b.remote[i].ID == id {
			return &b.remote[i], nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrBrickNotFound, id)
}

// FindRemoteRelease returns the brick of the remote bricks index with the given id and its release
// to install. The release must support the board.
func (b *BricksIndex) FindRemoteRelease(id string, version *semver.Version, platform platform.Platform) (*RemoteBrick, *RemoteRelease, error) {
	brick, err := b.FindRemoteBrick(id)
	if err != nil {
		return nil, nil, err
	}
	if version != nil {
		release, err := brick.FindRelease(version, platform)
		if err != nil {
			return nil, nil, err
		}
		return brick, release, nil
	}
	latest := brick.latestRelease()
	if latest == nil {
		return nil, nil, fmt.Errorf("%w: %s has no releases", ErrReleaseNotFound, id)
	}
	if !latest.SupportsBoard(platform) {
		return nil, nil, fmt.Errorf("%w: the latest version of %s, %s, does not support %s", ErrUnsupportedBoard, id, latest.Version, platform.BoardName)
	}
	return brick, latest, nil
}

// latestRelease returns the release with the highest version, whatever the boards it supports,
// or nil if the brick has no releases.
func (b *RemoteBrick) latestRelease() *RemoteRelease {
	var latest *RemoteRelease
	for i := range b.Releases {
		if r := &b.Releases[i]; latest == nil || r.Version.GreaterThan(latest.Version) {
			latest = r
		}
	}
	return latest
}

// FindRelease returns the release with the given version or, if version is nil,
// the latest release that supports the board of platform.
func (b *RemoteBrick) FindRelease(version *semver.Version, platform platform.Platform) (*RemoteRelease, error) {
	if version == nil {
		if latest := b.Latest(platform); latest != nil {
			return latest, nil
		}
		return nil, fmt.Errorf("%w: no release of %s supports %s", ErrUnsupportedBoard, b.ID, platform.BoardName)
	}
	for i := range b.Releases {
		r := &b.Releases[i]
		if !r.Version.Equal(version) {
			continue
		}
		if !r.SupportsBoard(platform) {
			return nil, fmt.Errorf("%w: %s@%s does not support %s", ErrUnsupportedBoard, b.ID, version, platform.BoardName)
		}
		return r, nil
	}
	return nil, fmt.Errorf("%w: %s@%s", ErrReleaseNotFound, b.ID, version)
}

// Latest returns the release with the highest version that supports the board of platform,
// or nil if there is none.
func (b *RemoteBrick) Latest(platform platform.Platform) *RemoteRelease {
	var latest *RemoteRelease
	for i := range b.Releases {
		r := &b.Releases[i]
		if r.SupportsBoard(platform) && (latest == nil || r.Version.GreaterThan(latest.Version)) {
			latest = r
		}
	}
	return latest
}

// SupportedReleases returns the releases that support the board of platform, sorted by version.
func (b *RemoteBrick) SupportedReleases(platform platform.Platform) []*RemoteRelease {
	var res []*RemoteRelease
	for i := range b.Releases {
		if b.Releases[i].SupportsBoard(platform) {
			res = append(res, &b.Releases[i])
		}
	}
	slices.SortFunc(res, func(a, b *RemoteRelease) int { return a.Version.CompareTo(b.Version) })
	return res
}

// SearchRemote returns the bricks of the remote bricks index that contain every word of query
// ignoring case and have a release that supports the platform. The results are sorted by id. An
// empty query matches all the bricks.
func (b *BricksIndex) SearchRemote(query string, platform platform.Platform) []*RemoteBrick {
	res := []*RemoteBrick{}
	for i := range b.remote {
		r := &b.remote[i]
		if r.Latest(platform) == nil {
			continue
		}
		if r.matches(query) {
			res = append(res, r)
		}
	}
	slices.SortFunc(res, func(a, b *RemoteBrick) int { return cmp.Compare(a.ID, b.ID) })
	return res
}

// matches reports whether every word of query is contained in the brick, ignoring case.
func (b RemoteBrick) matches(query string) bool {
	return MatchesQuery(query, b.ID, b.Name, b.Namespace, b.Author, b.Description)
}
