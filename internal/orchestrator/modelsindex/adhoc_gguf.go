// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package modelsindex

// The discovery rules here mirror the ad-hoc GGUF part of list_models.py and its
// gguf_naming.py, download_marker.py and model_metadata.py helpers in
// arduino/app-bricks-py at bricks/0.14.0.
import (
	"encoding/json/v2"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
)

const (
	llamacppDirName     = "llamacpp"
	metadataFileName    = ".arduino_metadata.yaml"
	downloadMarkerName  = ".download"
	multimodalModelTail = "-multimodal"
	userModelOrigin     = "user"
	ggufFileSuffix      = ".gguf"
)

type ggufDeclaration struct {
	Directory   string
	Filename    string
	HasFilename bool
	ModelID     string
	Multimodal  bool
}

func declaredGGUFModels(models []AIModel) []ggufDeclaration {
	var declarations []ggufDeclaration
	for _, model := range models {
		if model.Deployment == nil {
			continue
		}
		for _, platform := range model.Deployment.Variables {
			for _, config := range platform {
				variables := config.Variables
				if modelSubdir(variables["models_repository"]) != llamacppDirName {
					continue
				}
				directory := strings.Trim(variables["model_directory"], "/")
				if directory == "" {
					continue
				}
				filename := ggufBasename(variables["model_url"])
				declaration := ggufDeclaration{
					Directory:   directory,
					Filename:    filename,
					HasFilename: filename != "",
					ModelID:     model.ID,
					Multimodal:  variables["model_mmproj_url"] != "",
				}
				if !slices.Contains(declarations, declaration) {
					declarations = append(declarations, declaration)
				}
			}
		}
	}
	return declarations
}

// modelSubdir is get_model_subdir from common/models_list.py.
func modelSubdir(repository string) string {
	// Absolute or nested paths are split on "/models/"; relative paths start
	// with "models/"; bare repository names are returned unchanged.
	if _, after, found := strings.CutLast(repository, "/models/"); found {
		return after
	}
	return strings.TrimPrefix(repository, "models/")
}

// urlBasename returns the last path segment of a URL or compact Hugging Face
// key without its query string. It mirrors the Python string operations and
// deliberately does not percent-decode the result.
func urlBasename(raw string) string {
	base := raw
	if before, _, found := strings.Cut(base, "?"); found {
		base = before
	}
	base = strings.TrimRight(base, "/")
	if _, after, found := strings.CutLast(base, "/"); found {
		return after
	}
	return base
}

func ggufBasename(modelURL string) string {
	base := urlBasename(modelURL)
	if _, after, found := strings.CutLast(base, ":"); found {
		base = after
	}
	if !strings.HasSuffix(base, ggufFileSuffix) {
		return ""
	}
	return base
}

func declarationCovers(declaration ggufDeclaration, relDir, filename string, multimodal bool) bool {
	if declaration.Multimodal != multimodal {
		return false
	}
	if relDir != declaration.Directory && !strings.HasPrefix(relDir, declaration.Directory+"/") {
		return false
	}
	return !declaration.HasFilename || (filename != "" && declaration.Filename == filename)
}

func declaredModelID(declarations []ggufDeclaration, relDir, filename string, taken map[string]bool, multimodal bool) string {
	for _, declaration := range declarations {
		if taken[declaration.ModelID] {
			continue
		}
		if declarationCovers(declaration, relDir, filename, multimodal) {
			return declaration.ModelID
		}
	}
	return ""
}

type downloadRecord struct {
	ModelOrigin string         `yaml:"model_origin"`
	ModelID     string         `yaml:"model_id"`
	Handler     string         `yaml:"handler"`
	Inputs      map[string]any `yaml:"inputs"`
	Files       []string       `yaml:"files"`
}

type metadataDocument struct {
	Models []downloadRecord `yaml:"models"`
}

func readMetadata(directory string) *metadataDocument {
	content, err := os.ReadFile(filepath.Join(directory, metadataFileName))
	if err != nil {
		return nil
	}
	var raw struct {
		Models []yaml.RawMessage `yaml:"models"`
	}
	if err := yaml.Unmarshal(content, &raw); err != nil {
		return nil
	}
	document := &metadataDocument{Models: make([]downloadRecord, 0, len(raw.Models))}
	for _, rawRecord := range raw.Models {
		var record downloadRecord
		if err := yaml.Unmarshal(rawRecord, &record); err != nil {
			continue
		}
		document.Models = append(document.Models, record)
	}
	return document
}

func recordNamesFile(record downloadRecord, relPath string) bool {
	name := baseName(relPath)
	for _, file := range record.Files {
		if file == relPath || baseName(file) == name {
			return true
		}
	}
	return false
}

func recordNamesProjector(record downloadRecord) bool {
	for _, file := range record.Files {
		if strings.Contains(baseName(file), "mmproj") {
			return true
		}
	}
	return false
}

type modelKinds struct {
	text       bool
	multimodal bool
}

func kindsOfRecord(record downloadRecord) modelKinds {
	hasProjector := recordNamesProjector(record)
	if !hasProjector {
		return modelKinds{text: true}
	}
	if strings.HasSuffix(record.ModelID, multimodalModelTail) {
		return modelKinds{multimodal: true}
	}
	return modelKinds{text: true, multimodal: true}
}

func recordedKinds(document *metadataDocument, relPath string) modelKinds {
	var kinds modelKinds
	if document == nil {
		return kinds
	}
	for _, record := range document.Models {
		if !recordNamesFile(record, relPath) {
			continue
		}
		recordKinds := kindsOfRecord(record)
		kinds.text = kinds.text || recordKinds.text
		kinds.multimodal = kinds.multimodal || recordKinds.multimodal
	}
	return kinds
}

// fileKinds reports which of the two models of a GGUF the records name, walking
// from the file's directory up to baseDir like fileRecord.
func fileKinds(modelFile, baseDir string) modelKinds {
	modelPath, err := filepath.Abs(modelFile)
	if err != nil {
		return modelKinds{}
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return modelKinds{}
	}
	directory := filepath.Dir(modelPath)
	for {
		rel, err := filepath.Rel(directory, modelPath)
		if err == nil {
			kinds := recordedKinds(readMetadata(directory), filepath.ToSlash(rel))
			if kinds.text || kinds.multimodal {
				return kinds
			}
		}
		parent := filepath.Dir(directory)
		if directory == base || parent == directory {
			return modelKinds{}
		}
		directory = parent
	}
}

func recordForFile(document *metadataDocument, relPath string, multimodal *bool) *downloadRecord {
	if document == nil {
		return nil
	}
	for i := range document.Models {
		record := &document.Models[i]
		if multimodal != nil && recordNamesProjector(*record) != *multimodal {
			continue
		}
		if recordNamesFile(*record, relPath) {
			return record
		}
	}
	return nil
}

// fileRecord finds the download record describing modelFile, walking from its
// directory up to baseDir. A nil multimodal accepts either kind of record.
func fileRecord(modelFile, baseDir string, multimodal *bool) *downloadRecord {
	modelPath, err := filepath.Abs(modelFile)
	if err != nil {
		return nil
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return nil
	}
	directory := filepath.Dir(modelPath)
	for {
		rel, err := filepath.Rel(directory, modelPath)
		if err == nil {
			if record := recordForFile(readMetadata(directory), filepath.ToSlash(rel), multimodal); record != nil {
				return record
			}
		}
		parent := filepath.Dir(directory)
		if directory == base || parent == directory {
			return nil
		}
		directory = parent
	}
}

func ggufModelName(relPath string, record *downloadRecord) string {
	if record != nil && record.ModelOrigin == userModelOrigin {
		return strings.TrimSuffix(relPath, ggufFileSuffix)
	}
	return strings.TrimSuffix(baseName(relPath), ggufFileSuffix)
}

func baseName(posixPath string) string {
	if _, after, found := strings.CutLast(posixPath, "/"); found {
		return after
	}
	return posixPath
}

type downloadMarker map[string]any

func readMarker(markerPath string) downloadMarker {
	content, err := os.ReadFile(markerPath)
	if err != nil {
		return nil
	}
	text := strings.TrimSpace(string(content))
	if text == "" {
		return downloadMarker{}
	}
	var marker downloadMarker
	if err := json.Unmarshal([]byte(text), &marker); err != nil || marker == nil {
		return downloadMarker{"model_directory": text}
	}
	return marker
}

func markerString(marker downloadMarker, key string) string {
	value, _ := marker[key].(string)
	return value
}

func markerPatterns(marker downloadMarker) ([]string, bool) {
	raw, present := marker["file_patterns"]
	if !present {
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	patterns := make([]string, 0, len(items))
	for _, item := range items {
		if pattern, ok := item.(string); ok {
			patterns = append(patterns, pattern)
		}
	}
	return patterns, true
}

func markerCoversFile(marker downloadMarker, filename string) bool {
	patterns, present := markerPatterns(marker)
	if !present || len(patterns) == 0 {
		return true
	}
	for _, pattern := range patterns {
		if matched, err := path.Match(pattern, filename); err == nil && matched {
			return true
		}
	}
	return false
}

func markerIsMultimodal(marker downloadMarker) bool {
	patterns, present := markerPatterns(marker)
	if !present {
		return false
	}
	for _, pattern := range patterns {
		if strings.Contains(pattern, "mmproj") {
			return true
		}
	}
	return false
}

func markerModelName(marker downloadMarker, root string) string {
	modelURL := markerString(marker, "model_url")
	if modelURL != "" {
		tail := urlBasename(modelURL)
		if stem, ok := strings.CutSuffix(tail, ggufFileSuffix); ok {
			return stem
		}
		if tail != "" {
			return tail
		}
	}
	if directory := markerString(marker, "model_directory"); directory != "" {
		trimmed := strings.TrimRight(directory, "/")
		if trimmed == "" {
			return ""
		}
		return baseName(trimmed)
	}
	return filepath.Base(strings.TrimRight(root, string(os.PathSeparator)))
}

type discoveredModel struct {
	ID           string
	Name         string
	RelDir       string
	Filename     string
	Multimodal   bool
	HasProjector bool
	Record       *downloadRecord
}

// usableAdHocModel applies the checks userDownloadModel makes before a listed
// ad-hoc model becomes part of the models index.
func (m *ModelsIndex) usableAdHocModel(model discoveredModel) bool {
	record := model.Record
	if record == nil || record.Handler == "" || len(record.Inputs) == 0 || record.ModelID != model.ID {
		return false
	}
	if m.Handlers == nil {
		return false
	}
	_, knownHandler := m.Handlers.GetHandlerByID(record.Handler)
	return knownHandler
}

func (m ModelsIndex) discoverAdHocModels() []discoveredModel {
	if m.modelsDir == nil {
		return nil
	}
	llamacppDir := m.modelsDir.Join(llamacppDirName).String()
	info, err := os.Stat(llamacppDir)
	if err != nil || !info.IsDir() {
		return nil
	}

	var found []discoveredModel
	var walk func(directory, relDir string)
	walk = func(directory, relDir string) {
		entries, err := os.ReadDir(directory)
		if err != nil {
			slog.Warn("cannot read models directory", "path", directory, "err", err)
			return
		}
		var ggufFiles []string
		var dirs []string
		for _, entry := range entries {
			if entry.IsDir() {
				dirs = append(dirs, entry.Name())
			} else if strings.HasSuffix(entry.Name(), ggufFileSuffix) {
				ggufFiles = append(ggufFiles, entry.Name())
			}
		}
		found = append(found, discoverDirectory(llamacppDir, directory, relDir, ggufFiles, m.ggufDeclarations)...)
		for _, name := range dirs {
			nextRel := name
			if relDir != "" {
				nextRel = relDir + "/" + name
			}
			walk(filepath.Join(directory, name), nextRel)
		}
	}
	walk(llamacppDir, "")
	return m.resolveAdHocModels(found)
}

func discoverDirectory(llamacppDir, directory, relDir string, ggufFiles []string, declarations []ggufDeclaration) []discoveredModel {
	marker := readMarker(filepath.Join(directory, downloadMarkerName))
	if len(ggufFiles) == 0 && marker == nil {
		return nil
	}
	var mmprojPath string
	for _, file := range ggufFiles {
		if strings.Contains(file, "mmproj") {
			mmprojPath = filepath.Join(directory, file)
			break
		}
	}
	markerMultimodal := marker != nil && markerIsMultimodal(marker)
	markerListed := false
	var found []discoveredModel

	for _, file := range ggufFiles {
		if strings.Contains(file, "mmproj") {
			continue
		}
		fullPath := filepath.Join(directory, file)
		relPath := file
		if relDir != "" {
			relPath = relDir + "/" + file
		}
		record := fileRecord(fullPath, llamacppDir, nil)
		kinds := fileKinds(fullPath, llamacppDir)
		for _, multimodal := range []bool{false, true} {
			if multimodal && mmprojPath == "" {
				continue
			}
			modelFiles := []string{fullPath}
			if multimodal {
				modelFiles = append(modelFiles, mmprojPath)
			}
			downloading := marker != nil && slices.ContainsFunc(modelFiles, func(p string) bool {
				return markerCoversFile(marker, filepath.Base(p))
			})
			if downloading && multimodal == markerMultimodal {
				markerListed = true
			}
			name := ggufModelName(relPath, record)
			if record == nil && downloading {
				declaredHere := slices.ContainsFunc(declarations, func(declaration ggufDeclaration) bool {
					return declarationCovers(declaration, relDir, file, multimodal)
				})
				if !declaredHere {
					name = strings.TrimSuffix(relPath, ggufFileSuffix)
				}
			}
			if multimodal {
				name += multimodalModelTail
			}
			ownRecord := fileRecord(fullPath, llamacppDir, &multimodal)
			if ownRecord == nil && !multimodal && kinds.text {
				ownRecord = record
			}
			found = append(found, discoveredModel{
				ID:           "llamacpp:" + name,
				Name:         name,
				RelDir:       relDir,
				Filename:     file,
				Multimodal:   multimodal,
				HasProjector: multimodal,
				Record:       ownRecord,
			})
		}
	}

	if marker != nil && !markerListed {
		name := markerModelName(marker, directory)
		filename := ggufBasename(markerString(marker, "model_url"))
		declaredHere := slices.ContainsFunc(declarations, func(declaration ggufDeclaration) bool {
			return declarationCovers(declaration, relDir, filename, markerMultimodal)
		})
		if !declaredHere && relDir != "" {
			name = relDir + "/" + name
		}
		if markerMultimodal {
			name += multimodalModelTail
		}
		var ownRecord *downloadRecord
		if filename != "" {
			var selector *bool
			if markerMultimodal {
				selector = new(markerMultimodal)
			}
			ownRecord = fileRecord(filepath.Join(directory, filename), llamacppDir, selector)
		}
		found = append(found, discoveredModel{
			ID:           "llamacpp:" + name,
			Name:         name,
			RelDir:       relDir,
			Filename:     filename,
			Multimodal:   markerMultimodal,
			HasProjector: false,
			Record:       ownRecord,
		})
	}
	return found
}

func (m ModelsIndex) resolveAdHocModels(found []discoveredModel) []discoveredModel {
	declaredIDs := make(map[string]bool, len(m.InternalModels))
	for _, model := range m.InternalModels {
		// Only these catalog entries appear in the listing the host filters: a
		// pre-loaded one, or one deployed on at least one platform.
		if model.Deployment != nil && (model.Deployment.PreLoaded || len(model.Deployment.Variables) > 0) {
			declaredIDs[model.ID] = true
		}
	}
	knownIDs := make(map[string]bool, len(declaredIDs)+len(found))
	for id := range declaredIDs {
		knownIDs[id] = true
	}
	mergedIDs := make(map[string]bool)
	resolved := make([]discoveredModel, 0, len(found))
	for _, model := range found {
		declaredID := declaredModelID(m.ggufDeclarations, model.RelDir, model.Filename, mergedIDs, model.Multimodal)
		if declaredID != "" && declaredIDs[declaredID] {
			mergedIDs[declaredID] = true
			continue
		}
		if knownIDs[model.ID] {
			qualified := model.Name
			if model.RelDir != "" {
				qualified = model.RelDir + "/" + model.Name
			}
			model.ID = "llamacpp:" + qualified
			model.Name = qualified
		}
		resolved = append(resolved, model)
		knownIDs[model.ID] = true
	}
	return resolved
}
