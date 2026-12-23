// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package bricks

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/arduino/go-paths-helper"
	yaml "github.com/goccy/go-yaml"
	"go.bug.st/f"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/modelid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/appid"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

var (
	ErrBrickNotFound   = errors.New("brick not found")
	ErrCannotSaveBrick = errors.New("cannot save brick instance")
	ErrBrickNotLocal   = errors.New("brick is not a local brick")
	ErrBrickIDConflict = errors.New("a brick with the new id already exists")
	// ErrBrickNotInstalled is returned when a brick that is not installed is configured: its
	// variables and models are not known until it is installed.
	ErrBrickNotInstalled = errors.New("brick not installed")
	// ErrVersionNotUpdatable is returned when an update changes the version of a brick.
	ErrVersionNotUpdatable = errors.New("the version of a brick cannot be updated, add the brick again with the new version")
)

// ModelLookup finds the AI models a brick can use.
type ModelLookup struct {
	// CompatibleWithBrick lists the models the brick can use, with their plain ids.
	CompatibleWithBrick func(ctx context.Context, brickID string) ([]AIModel, error)
	// ModelForBrick returns the id of the model, and false if the brick cannot use it.
	ModelForBrick func(ctx context.Context, modelID, brickID string) (string, bool, error)
}

// NoModelLookup has no model: a brick lists none and cannot set one.
var NoModelLookup = ModelLookup{
	CompatibleWithBrick: func(context.Context, string) ([]AIModel, error) { return nil, nil },
	ModelForBrick:       func(context.Context, string, string) (string, bool, error) { return "", false, nil },
}

type Service struct {
	models       ModelLookup
	bricksLoader *bricksindex.Loader
}

func NewService(
	models ModelLookup,
	bricksLoader *bricksindex.Loader,
) *Service {
	return &Service{
		models:       models,
		bricksLoader: bricksLoader,
	}
}

// List returns the installed bricks and the bricks of the remote index that are not installed, sorted by name.
func (s *Service) List(platform platform.Platform) BrickListResult {
	return s.Search("", platform)
}

// Search returns the bricks of List that contain every word of query, ignoring case.
// An installed brick matches on its own fields and on the ones of its entry in the remote index.
func (s *Service) Search(query string, platform platform.Platform) BrickListResult {
	res := BrickListResult{Bricks: []BrickListItem{}}
	installed := make(map[string]bool)

	bricksIndex := s.bricksLoader.Load()
	for _, brick := range bricksIndex.ListBricks() {
		installed[brick.ID] = true
		fields := []string{brick.ID, brick.Name, brick.Namespace, brick.Author, brick.Description}
		var releases []*bricksindex.RemoteRelease
		if brick.Source.IsIndex() {
			if remoteBrick, err := bricksIndex.Remote().FindBrick(brick.ID); err == nil {
				fields = append(fields, remoteBrick.ID, remoteBrick.Name, remoteBrick.Namespace, remoteBrick.Author, remoteBrick.Description)
				releases = remoteBrick.SupportedReleases(platform)
			}
		}
		if !bricksindex.MatchesQuery(query, fields...) {
			continue
		}
		item := BrickListItem{
			ID:           brick.ID,
			Name:         brick.Name,
			Author:       brick.Author,
			Description:  brick.Description,
			Category:     brick.Category,
			RequireModel: brick.RequireModel,
			Namespace:    brick.Namespace,
			Source:       brick.Source,
			RepoURL:      brick.RepoURL,
			License:      brick.License,
		}
		if brick.Source.IsIndex() {
			item.Orphan = bricksIndex.Remote().IsOrphan(brick)
			item.Versions = mergeVersions(bricksIndex.InstalledVersions(brick.ID), releases)
		}
		res.Bricks = append(res.Bricks, item)
	}

	for _, brick := range bricksIndex.Remote().Search(query, platform) {
		if installed[brick.ID] {
			continue
		}
		// Not installed: the releases for the board, from the newest.
		versions := mergeVersions(nil, brick.SupportedReleases(platform))
		res.Bricks = append(res.Bricks, BrickListItem{
			ID:          brick.ID,
			Name:        brick.Name,
			Author:      brick.Author,
			Description: brick.Description,
			Namespace:   brick.Namespace,
			Source:      bricksindex.Index,
			RepoURL:     brick.RepoURL,
			License:     brick.License,
			Versions:    versions,
		})
	}

	slices.SortFunc(res.Bricks, func(a, b BrickListItem) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return res
}

// mergeVersions merges the installed versions and the releases in the index for the board, sorted
// from the newest. A version in both lists keeps the spelling and the size of the release.
// Installed versions that are not valid are skipped. releases are nil if the brick is not in the index.
func mergeVersions(installed []string, released []*bricksindex.RemoteRelease) []BrickVersion {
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

func (s *Service) AppBrickInstancesList(a *app.ArduinoApp) AppBrickInstancesResult {
	res := AppBrickInstancesResult{BrickInstances: make([]AppBrickInstanceListItem, len(a.Descriptor.Bricks))}
	// The remote bricks index is the one of the board, also for a release.
	boardIndex := s.bricksLoader.Load()
	bricksIndex := a.Bricks(boardIndex)
	for i, brickInstance := range a.Descriptor.Bricks {
		brick, status := bricksIndex.FindAppBrick(brickInstance.ID, brickInstance.Version)
		if status == bricksindex.AppBrickNotFound {
			remote, err := boardIndex.Remote().FindBrick(brickInstance.ID)
			if err != nil {
				res.BrickInstances[i] = AppBrickInstanceListItem{
					ID:      brickInstance.ID,
					Name:    brickInstance.ID,
					Status:  string(status),
					Version: brickInstance.Version,
				}
			} else {
				res.BrickInstances[i] = AppBrickInstanceListItem{
					ID:          brickInstance.ID,
					Name:        remote.Name,
					Author:      remote.Author,
					Description: remote.Description,
					RepoURL:     remote.RepoURL,
					License:     remote.License,
					Status:      string(bricksindex.AppBrickNotInstalled),
					Source:      bricksindex.Index,
					Version:     brickInstance.Version,
				}
			}
			continue
		}

		variablesMap, configVariables := getInstanceBrickConfigVariableDetails(brick, brickInstance.Variables)

		res.BrickInstances[i] = AppBrickInstanceListItem{
			ID:              brick.ID,
			Name:            brick.Name,
			Author:          brick.Author,
			Namespace:       brick.Namespace,
			Description:     brick.Description,
			Category:        brick.Category,
			RepoURL:         brick.RepoURL,
			License:         brick.License,
			Status:          string(status),
			Source:          brick.Source,
			Version:         brick.Version,
			RequireModel:    brick.RequireModel,
			ModelID:         modelid.Encode(cmp.Or(brickInstance.Model, brick.ModelName)),
			Variables:       variablesMap,
			ConfigVariables: configVariables,
			// Deprecated: always empty here, a container run is too expensive for a list. Use AppBrickInstanceDetails.
			CompatibleModels: []AIModel{},
		}

	}
	return res
}

// compatibleModels lists the models the brick can use, with the ids encoded.
func compatibleModels(ctx context.Context, models ModelLookup, brickID string) []AIModel {
	matches, err := models.CompatibleWithBrick(ctx, brickID)
	if err != nil {
		slog.Warn("cannot get models info, brick compatibility list may be incomplete", "brick", brickID, "err", err)
	}
	return f.Map(matches, func(m AIModel) AIModel {
		m.ID = modelid.Encode(m.ID)
		return m
	})
}

func (s *Service) AppBrickInstanceDetails(ctx context.Context, a *app.ArduinoApp, brickID string) (AppBrickInstanceDetails, error) {
	// The remote bricks index is the one of the board, also for a release.
	boardIndex := s.bricksLoader.Load()
	bricksIndex := a.Bricks(boardIndex)
	// Check if the brick is already added in the app
	brickIndex := slices.IndexFunc(a.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == brickID })
	if brickIndex == -1 {
		if _, found := bricksIndex.FindBrickByID(brickID); !found {
			return AppBrickInstanceDetails{}, ErrBrickNotFound
		}
		return AppBrickInstanceDetails{}, fmt.Errorf("brick %s not added in the app", brickID)
	}
	brickInstance := a.Descriptor.Bricks[brickIndex]

	brick, status := bricksIndex.FindAppBrick(brickInstance.ID, brickInstance.Version)
	if status == bricksindex.AppBrickNotFound {
		// check in the remote brick index
		remote, err := boardIndex.Remote().FindBrick(brickInstance.ID)
		if err != nil {
			return AppBrickInstanceDetails{
				ID:      brickInstance.ID,
				Name:    brickInstance.ID,
				Status:  string(status),
				Version: brickInstance.Version,
			}, nil
		}
		return AppBrickInstanceDetails{
			ID:               brickID,
			Name:             remote.Name,
			Author:           remote.Author,
			Description:      remote.Description,
			RepoURL:          remote.RepoURL,
			License:          remote.License,
			Status:           string(bricksindex.AppBrickNotInstalled),
			Source:           bricksindex.Index,
			Version:          brickInstance.Version,
			CompatibleModels: []AIModel{},
		}, nil
	}

	variables, configVariables := getInstanceBrickConfigVariableDetails(brick, brickInstance.Variables)

	var readme string
	if r, err := brick.GetReadmeFile(); err == nil {
		readme = r
	} else {
		slog.Warn("cannot open readme for brick", slog.String("brickID", brick.ID), slog.Any("error", err.Error()))
	}

	return AppBrickInstanceDetails{
		ID:               brickID,
		Name:             brick.Name,
		Author:           brick.Author,
		Namespace:        brick.Namespace,
		Description:      brick.Description,
		Category:         brick.Category,
		RepoURL:          brick.RepoURL,
		License:          brick.License,
		Status:           string(status),
		Source:           brick.Source,
		Version:          brick.Version,
		RequireModel:     brick.RequireModel,
		Variables:        variables,
		ConfigVariables:  configVariables,
		ModelID:          modelid.Encode(cmp.Or(brickInstance.Model, brick.ModelName)),
		CompatibleModels: compatibleModels(ctx, s.models, brick.ID),
		Readme:           readme,
	}, nil
}

func getInstanceBrickConfigVariableDetails(
	brick *bricksindex.Brick, userVariables map[string]string,
) (map[string]string, []BrickConfigVariable) {
	variablesMap := make(map[string]string, len(brick.Variables))
	variableDetails := make([]BrickConfigVariable, 0, len(brick.Variables))

	for _, v := range brick.Variables {
		if v.Hidden {
			continue
		}
		finalValue := v.DefaultValue

		userValue, ok := userVariables[v.Name]
		if ok {
			finalValue = userValue
		}
		variablesMap[v.Name] = finalValue

		variableDetails = append(variableDetails, BrickConfigVariable{
			Name:        v.Name,
			Value:       finalValue,
			Description: v.Description,
			Required:    v.IsRequired(),
		})
	}

	return variablesMap, variableDetails
}

func (s *Service) BricksDetails(ctx context.Context, id string, idProvider *appid.Provider,
	cfg config.Configuration, platform platform.Platform) (BrickDetailsResult, error) {
	bricksIndex := s.bricksLoader.Load()
	brick, found := bricksIndex.FindBrickByID(id)
	if !found {
		remoteBrick, err := bricksIndex.Remote().FindBrick(id)
		if err != nil {
			return BrickDetailsResult{}, ErrBrickNotFound
		}

		latest := remoteBrick.Latest(platform)
		if latest == nil {
			return BrickDetailsResult{}, ErrBrickNotFound
		}

		// Not installed: the releases for the board, from the newest.
		versions := mergeVersions(nil, remoteBrick.SupportedReleases(platform))
		return BrickDetailsResult{
			ID:               remoteBrick.ID,
			Name:             remoteBrick.Name,
			Author:           remoteBrick.Author,
			Description:      remoteBrick.Description,
			Namespace:        remoteBrick.Namespace,
			ReadmeURL:        latest.ReadmeURL,
			Source:           bricksindex.Index,
			RepoURL:          remoteBrick.RepoURL,
			License:          remoteBrick.License,
			CodeExamples:     []CodeExample{},
			UsedByApps:       []AppReference{},
			CompatibleModels: []AIModel{},
			ConfigVariables:  []BrickConfigVariable{},
			Versions:         versions,
		}, nil
	}

	readme, err := brick.GetReadmeFile()
	if err != nil {
		slog.Warn("cannot open readme for brick", slog.String("brickID", brick.ID), slog.Any("error", err.Error()))
	}

	var apiDocsPath string
	if p, ok := brick.GetApiDocPath(); ok {
		apiDocsPath = p.String()
	} else {
		slog.Warn("cannot load API doc", slog.String("brickID", brick.ID))
	}

	brickNamespace, brickName, err := bricksindex.ParseBrickID(brick.ID)
	if err != nil {
		slog.Warn("invalid brick id", "brickID", brick.ID, "error", err.Error())
	}

	examplesDir := cfg.ExamplesBaseDir().Join("bricks", brickNamespace, brickName)
	var orphan bool
	var versions []BrickVersion
	if brick.Source.IsIndex() {
		examplesDir = brick.ExamplesPath // installed from the index: <ver>/examples
		var releases []*bricksindex.RemoteRelease
		if remoteBrick, err := bricksIndex.Remote().FindBrick(brick.ID); err == nil {
			releases = remoteBrick.SupportedReleases(platform)
		}
		orphan = bricksIndex.Remote().IsOrphan(*brick)
		versions = mergeVersions(bricksIndex.InstalledVersions(brick.ID), releases)
	}
	codeExamples := getBrickExamplesInfo(idProvider, examplesDir)

	usedByApps, err := getUsedByApps(cfg, brick.ID, idProvider, platform)
	if err != nil {
		slog.Warn("unable to get used by apps for brick", slog.String("brickID", brick.ID), slog.Any("error", err.Error()))
	}

	variables, configVariables := getBrickConfigVariableDetails(brick)

	return BrickDetailsResult{
		ID:                        id,
		Name:                      brick.Name,
		Author:                    brick.Author,
		Description:               brick.Description,
		Category:                  brick.Category,
		RequireModel:              brick.RequireModel,
		Variables:                 variables,
		Readme:                    readme,
		ApiDocsPath:               apiDocsPath,
		CodeExamples:              codeExamples,
		UsedByApps:                usedByApps,
		CompatibleModels:          compatibleModels(ctx, s.models, brick.ID),
		ConfigVariables:           configVariables,
		AIFrameworksCompatibility: brick.AIFrameworksCompatibility,
		Source:                    brick.Source,
		Namespace:                 brick.Namespace,
		Orphan:                    orphan,
		RepoURL:                   brick.RepoURL,
		License:                   brick.License,
		Versions:                  versions,
	}, nil
}

func getBrickExamplesInfo(idProvider *appid.Provider, examplesPath *paths.Path) []CodeExample {
	var codeExamples = []CodeExample{}

	dirEntries, err := examplesPath.ReadDir()
	if err != nil {
		slog.Warn("cannot read examples directory", slog.Any("error", err.Error()))
		return []CodeExample{}
	}

	for _, brickExamplePath := range dirEntries {
		id, err := idProvider.IDFromPath(brickExamplePath)
		if err != nil {
			slog.Warn("Invalid path", slog.String("brickExamplePath", brickExamplePath.String()))
			continue
		}

		loadedApp, err := app.Load(id.ToPath())
		if err != nil {
			slog.Warn("App referenced in examples not found", slog.String("brickExamplePath", brickExamplePath.String()))
			continue
		}

		mainPy := brickExamplePath.Join("python", "main.py")

		codeExamples = append(codeExamples, CodeExample{
			Path:        mainPy.String(),
			EncodedID:   id.String(),
			Name:        loadedApp.Name,
			Description: loadedApp.Descriptor.Description,
		})
	}

	return codeExamples
}

func getBrickConfigVariableDetails(
	brick *bricksindex.Brick) (map[string]BrickVariable, []BrickConfigVariable) {
	variablesMap := make(map[string]BrickVariable, len(brick.Variables))
	variableDetails := make([]BrickConfigVariable, 0, len(brick.Variables))

	for _, v := range brick.Variables {
		if v.Hidden {
			continue
		}
		variablesMap[v.Name] = BrickVariable{
			DefaultValue: v.DefaultValue,
			Description:  v.Description,
			Required:     v.IsRequired(),
		}

		variableDetails = append(variableDetails, BrickConfigVariable{
			Name:        v.Name,
			Value:       v.DefaultValue,
			Description: v.Description,
			Required:    v.IsRequired(),
		})
	}

	return variablesMap, variableDetails
}

// Additional core-and-foundational and brick paths are not processed here;
// we do not want them to appear in the brick example list.
func getUsedByApps(cfg config.Configuration, brickId string, idProvider *appid.Provider, platform platform.Platform) ([]AppReference, error) {
	pathsToExplore := paths.NewPathList()
	pathsToExplore.AddAll(cfg.ExamplesDirs(platform))
	pathsToExplore.Add(cfg.AppsDir())
	appPaths, err := app.FindAppsInFolders(pathsToExplore)
	if err != nil {
		slog.Error("unable to list apps", slog.String("error", err.Error()))
		return []AppReference{}, err
	}

	usedByApps := []AppReference{}
	for _, appPath := range appPaths {
		app, err := app.Load(appPath)
		if err != nil {
			// we are not considering the broken apps
			slog.Warn("unable to parse app.yaml, skipping", slog.String("path", appPath.String()), slog.Any("error", err.Error()))
			continue
		}

		for _, b := range app.Descriptor.Bricks {
			if b.ID == brickId {
				id, err := idProvider.IDFromPath(app.FullPath)
				if err != nil {
					return []AppReference{}, fmt.Errorf("failed to get app ID for %s: %w", app.FullPath, err)
				}
				usedByApps = append(usedByApps, AppReference{
					Name: app.Name,
					ID:   id.String(),
					Icon: app.Descriptor.Icon,
				})
				break
			}
		}
	}
	return usedByApps, nil
}

type BrickCreateUpdateRequest struct {
	ID string `json:"-"`
	// Version is nil to keep the version of the brick in the app, empty to unpin it.
	Version   *string           `json:"version" example:"1.2.0" description:"The version a third-party brick is pinned to, empty to unpin it. Omitted, the version of the brick in the app is kept. Only for the creation of a brick instance: an update cannot change it."`
	Model     *string           `json:"model" example:"bGxhbWFjcHA6Z2VtbWEtMy0xYi1pdC1RNF8w"`
	Variables map[string]string `json:"variables,omitempty"`
}

// BrickCreate adds the brick to the app, or replaces it if the app already has it. A
// third-party brick that is not installed is added without looking it up in the bricks index:
// the start of the app installs it. It cannot be configured, as its variables and models are not
// known until it is installed.
func (s *Service) BrickCreate(
	ctx context.Context,
	req BrickCreateUpdateRequest,
	appCurrent app.Editable,
) error {
	brickIndex := slices.IndexFunc(appCurrent.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == req.ID })
	var brickInstance app.Brick
	if brickIndex != -1 {
		brickInstance = appCurrent.Descriptor.Bricks[brickIndex]
	}
	brickInstance.ID = req.ID
	if req.Version != nil {
		brickInstance.Version = *req.Version
	}

	brick, err := appCurrent.Bricks(s.bricksLoader.Load()).CheckAppBrick(brickInstance.ID, brickInstance.Version)
	if err != nil {
		return err
	}
	if brick == nil {
		if len(req.Variables) > 0 || (req.Model != nil && *req.Model != "") {
			return fmt.Errorf("%w: %s cannot be configured before it is installed", ErrBrickNotInstalled, brickInstance.Reference())
		}
		brickInstance.Variables = nil
		return saveBrickInstance(appCurrent, brickIndex, brickInstance)
	}

	for name, reqValue := range req.Variables {
		value, exist := brick.GetVariable(name)
		if !exist {
			return fmt.Errorf("variable %q does not exist on brick %q", name, brick.ID)
		}
		if value.IsRequired() && reqValue == "" {
			return fmt.Errorf("required variable %q cannot be empty", name)
		}
	}

	for _, brickVar := range brick.Variables {
		if brickVar.IsRequired() {
			if _, exist := req.Variables[brickVar.Name]; !exist {
				slog.Warn("[Skip] a required variable is not set by user", slog.String("variable", brickVar.Name), slog.String("brick", brickVar.Name))
			}
		}
	}

	if req.Model != nil {
		model, found, err := s.models.ModelForBrick(ctx, *req.Model, req.ID)
		if err != nil {
			return fmt.Errorf("checking model %s: %w", *req.Model, err)
		}
		if !found {
			return fmt.Errorf("model %s does not exsist", *req.Model)
		}
		brickInstance.Model = model
	}
	brickInstance.Variables = req.Variables

	return saveBrickInstance(appCurrent, brickIndex, brickInstance)
}

// saveBrickInstance writes the brick instance in the app, at position or, if position is -1, as a new brick.
func saveBrickInstance(appCurrent app.Editable, position int, brickInstance app.Brick) error {
	if position == -1 {
		appCurrent.Descriptor.Bricks = append(appCurrent.Descriptor.Bricks, brickInstance)
	} else {
		appCurrent.Descriptor.Bricks[position] = brickInstance
	}

	if err := appCurrent.Save(); err != nil {
		return fmt.Errorf("cannot save brick instance with id %s", brickInstance.ID)
	}
	return nil
}

// ErrReleaseSecretsOnly is what every other change of an installed release gets: it
// runs what a build froze, and a secret is the only thing the build could not freeze.
var ErrReleaseSecretsOnly = errors.New("only the secrets of a release can be changed")

func (s *Service) BrickUpdate(
	ctx context.Context,
	req BrickCreateUpdateRequest,
	appCurrent app.ArduinoApp,
) error {
	// An app installed from a release is configured as any other, except that a build
	// froze every value but the secrets.
	isRelease := appCurrent.IsRelease()

	// A PATCH refuses to update the version of a brick
	if req.Version != nil {
		return ErrVersionNotUpdatable
	}

	bricksIndex := s.bricksLoader.Load()
	brickFromIndex, present := appCurrent.FindBrick(appCurrent.Bricks(bricksIndex), req.ID)
	if !present {
		return fmt.Errorf("brick %q not found into the brick index", req.ID)
	}

	brickPosition := slices.IndexFunc(appCurrent.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == req.ID })
	if brickPosition == -1 {
		return fmt.Errorf("brick %q not found into the bricks of the app", req.ID)
	}

	brickVariables := appCurrent.Descriptor.Bricks[brickPosition].Variables
	if len(brickVariables) == 0 {
		brickVariables = make(map[string]string)
	}
	brickModel := appCurrent.Descriptor.Bricks[brickPosition].Model

	if req.Model != nil && *req.Model != brickModel {
		if isRelease {
			return fmt.Errorf("%w: the model of a release is frozen", ErrReleaseSecretsOnly)
		}
		model, found, err := s.models.ModelForBrick(ctx, *req.Model, req.ID)
		if err != nil {
			return fmt.Errorf("checking model %s: %w", *req.Model, err)
		}
		if !found {
			return fmt.Errorf("model %s is not supported by brick %q", *req.Model, req.ID)
		}
		brickModel = model
	}

	secretValues := make(map[string]string)
	for name, updateValue := range req.Variables {
		value, exist := brickFromIndex.GetVariable(name)
		if !exist {
			return fmt.Errorf("variable %q does not exist on brick %q", name, brickFromIndex.ID)
		}
		if value.IsRequired() && updateValue == "" {
			return fmt.Errorf("required variable %q cannot be empty", name)
		}
		// A secret is written apart from the descriptor a build freezes: it is the one
		// value a release still takes.
		if value.Secret {
			secretValues[name] = updateValue
			continue
		}
		if isRelease {
			return fmt.Errorf("%w: %q is not a secret", ErrReleaseSecretsOnly, name)
		}
		if updateValue == "" {
			delete(brickVariables, name)
		} else {
			brickVariables[name] = updateValue
		}
	}

	if !isRelease {
		appCurrent.Descriptor.Bricks[brickPosition].Model = brickModel
		appCurrent.Descriptor.Bricks[brickPosition].Variables = brickVariables

		editable, err := appCurrent.GetAsEditable()
		if err != nil {
			return err
		}
		if err := editable.Save(); err != nil {
			return fmt.Errorf("cannot save brick instance with id %s: %w", req.ID, err)
		}
	}

	if len(secretValues) > 0 {
		if err := appCurrent.UpdateSecrets(bricksIndex, req.ID, secretValues); err != nil {
			return fmt.Errorf("cannot save the secrets of brick %s: %w", req.ID, err)
		}
	}
	return nil
}

func (s *Service) BrickDelete(
	appCurrent app.Editable,
	id string,
) error {
	if !slices.ContainsFunc(appCurrent.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == id }) {
		return ErrBrickNotFound
	}

	appCurrent.Descriptor.Bricks = slices.DeleteFunc(appCurrent.Descriptor.Bricks, func(b app.Brick) bool {
		return b.ID == id
	})

	if err := appCurrent.Save(); err != nil {
		return ErrCannotSaveBrick
	}
	return nil
}

// LocalBrickRename renames a local brick by changing its ID, folder name, and display name.
// The newID is derived from the newName by the caller (handler layer).
func (s *Service) LocalBrickRename(appCurrent app.Editable, oldID, newID, newName string) (_ LocalBrickRenameResult, _err error) {
	if oldID == newID {
		return LocalBrickRenameResult{}, fmt.Errorf("new brick id %q is the same as the current one", newID)
	}

	bricksIndex := s.bricksLoader.Load()
	localBrickIdx := slices.IndexFunc(appCurrent.LocalBricks, func(b bricksindex.Brick) bool { return b.ID == oldID })
	if localBrickIdx == -1 {
		if _, found := bricksIndex.FindBrickByID(oldID); found {
			return LocalBrickRenameResult{}, ErrBrickNotLocal
		}
		return LocalBrickRenameResult{}, ErrBrickNotFound
	}

	if _, exist := bricksIndex.WithAppBricks(appCurrent.LocalBricks).FindBrickByID(newID); exist {
		return LocalBrickRenameResult{}, ErrBrickIDConflict
	}

	oldBrickPath := appCurrent.LocalBricks[localBrickIdx].FullPath
	newBrickPath := appCurrent.LocalBricks[localBrickIdx].FullPath.Parent().Join(newID)

	if err := oldBrickPath.Rename(newBrickPath); err != nil {
		return LocalBrickRenameResult{}, fmt.Errorf("cannot rename brick folder: %w", err)
	}
	// Rollback to old name in case of any error in the following steps.
	defer func() {
		if _err != nil {
			_ = newBrickPath.Rename(oldBrickPath)
		}
	}()

	configPath := newBrickPath.Join("brick_config.yaml")
	oldBrickConfigContent, err := os.ReadFile(configPath.String())
	if err != nil {
		return LocalBrickRenameResult{}, fmt.Errorf("cannot read brick_config.yaml: %w", err)
	}
	if err := updateBrickConfig(configPath, newID, newName); err != nil {
		return LocalBrickRenameResult{}, fmt.Errorf("cannot update brick_config.yaml: %w", err)
	}
	// Rollback brick_config.yaml in case of any error in the following steps.
	defer func() {
		if _err != nil {
			_ = fatomic.WriteFile(configPath.String(), oldBrickConfigContent, os.FileMode(0644))
		}
	}()

	if i := slices.IndexFunc(appCurrent.Descriptor.Bricks, func(b app.Brick) bool { return b.ID == oldID }); i != -1 {
		appCurrent.Descriptor.Bricks[i].ID = newID

		// Rollback to old ID in case of any error in the following steps.
		defer func() {
			if _err != nil && i != -1 {
				appCurrent.Descriptor.Bricks[i].ID = oldID
				_ = appCurrent.Save()
			}
		}()

		if err := appCurrent.Save(); err != nil {
			return LocalBrickRenameResult{}, fmt.Errorf("cannot save app: %w", err)
		}
	}

	return LocalBrickRenameResult{ID: newID}, nil
}

func updateBrickConfig(brickConfigPath *paths.Path, newID, newName string) error {
	content, err := os.ReadFile(brickConfigPath.String())
	if err != nil {
		return fmt.Errorf("cannot read brick_config.yaml: %w", err)
	}

	var brick bricksindex.Brick
	if err := yaml.Unmarshal(content, &brick); err != nil {
		return fmt.Errorf("cannot unmarshal brick_config.yaml: %w", err)
	}

	brick.ID = newID
	brick.Name = newName

	updated, err := yaml.Marshal(brick)
	if err != nil {
		return fmt.Errorf("cannot marshal brick_config.yaml: %w", err)
	}

	if err := fatomic.WriteFile(brickConfigPath.String(), updated, os.FileMode(0644)); err != nil {
		return fmt.Errorf("cannot write brick_config.yaml: %w", err)
	}
	return nil
}
