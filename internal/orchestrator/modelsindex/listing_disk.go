// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package modelsindex

import (
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
)

const (
	downloadMarkerName   = ".download"
	metadataFileName     = ".arduino_metadata.yaml"
	bookkeepingPrefix    = ".arduino_metadata.yaml"
	llamacppRepoSubdir   = "llamacpp"
	multimodalSuffix     = "-multimodal"
	mmprojSubstring      = "mmproj"
	hfHandler            = "hf-handler"
	aiHubHandler         = "ai-hub-handler"
	edgeImpulseHandler   = "ei-handler"
	userListingOrigin    = "user"
	modelKindText        = "text"
	modelKindMultimodal  = "multimodal"
	builtInOriginListing = "built_in"
)

type downloadMarker struct {
	Handler          string
	ModelsRepository string
	ModelDirectory   string
	ModelURL         string
	FilePatterns     []string
	SizeMB           *float64
}

type diskMetadataRecord struct {
	ModelID     string         `yaml:"model_id"`
	ModelOrigin string         `yaml:"model_origin"`
	Handler     string         `yaml:"handler"`
	Inputs      map[string]any `yaml:"inputs"`
	Files       []string       `yaml:"files"`
}

type diskMetadataDoc struct {
	Models []diskMetadataRecord `yaml:"models"`
}

type scannedModel struct {
	entry      handlerModelEntry
	relDir     string
	filename   string
	multimodal bool
}

type ggufDeclaration struct {
	directory  string
	filename   string
	modelID    string
	multimodal bool
}

func (r *diskMetadataRecord) inputStrings() map[string]string {
	if len(r.Inputs) == 0 {
		return map[string]string{}
	}
	inputs := make(map[string]string, len(r.Inputs))
	for key, value := range r.Inputs {
		inputs[key] = fmt.Sprint(value)
	}
	return inputs
}

func (r *diskMetadataRecord) filesList() []string {
	if r == nil {
		return nil
	}
	files := make([]string, 0, len(r.Files))
	for _, file := range r.Files {
		if file != "" {
			files = append(files, file)
		}
	}
	return files
}

func (r *diskMetadataRecord) entryMetadata() *entryMetadata {
	if r == nil {
		return nil
	}
	return &entryMetadata{
		ModelID: r.ModelID,
		Handler: r.Handler,
		Inputs:  r.inputStrings(),
	}
}

func metadataRecords(doc *diskMetadataDoc) []*diskMetadataRecord {
	if doc == nil {
		return nil
	}
	records := make([]*diskMetadataRecord, 0, len(doc.Models))
	for i := range doc.Models {
		records = append(records, &doc.Models[i])
	}
	return records
}

func readMetadataDir(dir string) *diskMetadataDoc {
	data, err := os.ReadFile(filepath.Join(dir, metadataFileName))
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("cannot read model metadata", "dir", dir, "err", err)
		}
		return nil
	}
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		slog.Warn("cannot parse model metadata", "dir", dir, "err", err)
		return nil
	}
	root, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	doc := &diskMetadataDoc{}
	models, ok := root["models"].([]any)
	if !ok {
		return doc
	}
	for _, item := range models {
		mapping, ok := item.(map[string]any)
		if !ok {
			continue
		}
		doc.Models = append(doc.Models, metadataRecordFromMap(mapping))
	}
	return doc
}

func metadataRecordFromMap(raw map[string]any) diskMetadataRecord {
	record := diskMetadataRecord{
		ModelID:     stringField(raw, "model_id"),
		ModelOrigin: stringField(raw, "model_origin"),
		Handler:     stringField(raw, "handler"),
	}
	if inputs, ok := raw["inputs"].(map[string]any); ok {
		record.Inputs = inputs
	}
	switch files := raw["files"].(type) {
	case []any:
		for _, file := range files {
			if value, ok := file.(string); ok {
				record.Files = append(record.Files, value)
			}
		}
	case []string:
		record.Files = slices.Clone(files)
	}
	return record
}

func recordForModelID(doc *diskMetadataDoc, modelID string) *diskMetadataRecord {
	if doc == nil || modelID == "" {
		return nil
	}
	for _, record := range metadataRecords(doc) {
		if record.ModelID == modelID {
			return record
		}
	}
	return nil
}

func recordFiles(record *diskMetadataRecord) []string {
	return record.filesList()
}

func mainFiles(files []string) []string {
	main := make([]string, 0, len(files))
	for _, file := range files {
		if !strings.Contains(filepath.Base(file), mmprojSubstring) {
			main = append(main, file)
		}
	}
	return main
}

func namesFile(record *diskMetadataRecord, relPath string) bool {
	if record == nil {
		return false
	}
	name := filepath.Base(relPath)
	for _, file := range recordFiles(record) {
		if file == relPath || filepath.Base(file) == name {
			return true
		}
	}
	return false
}

func recordKinds(record *diskMetadataRecord) map[string]bool {
	files := recordFiles(record)
	main := mainFiles(files)
	if len(main) == len(files) {
		return map[string]bool{modelKindText: true}
	}
	if strings.HasSuffix(record.ModelID, multimodalSuffix) {
		return map[string]bool{modelKindMultimodal: true}
	}
	return map[string]bool{modelKindText: true, modelKindMultimodal: true}
}

func recordedKinds(doc *diskMetadataDoc, relPath string) map[string]bool {
	kinds := map[string]bool{}
	for _, record := range metadataRecords(doc) {
		if !namesFile(record, relPath) {
			continue
		}
		for kind := range recordKinds(record) {
			kinds[kind] = true
		}
	}
	return kinds
}

func recordForFile(doc *diskMetadataDoc, relPath string, multimodal *bool) *diskMetadataRecord {
	for _, record := range metadataRecords(doc) {
		files := recordFiles(record)
		namesProjector := len(mainFiles(files)) < len(files)
		if multimodal != nil && namesProjector != *multimodal {
			continue
		}
		if namesFile(record, relPath) {
			return record
		}
	}
	return nil
}

func absClean(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(path)
}

func walkMetadataDirs(modelFile, baseDir string, visit func(relPath string, doc *diskMetadataDoc) bool) {
	path := absClean(modelFile)
	base := absClean(baseDir)
	directory := filepath.Dir(path)
	for {
		rel, err := filepath.Rel(directory, path)
		if err != nil {
			return
		}
		if visit(filepath.ToSlash(rel), readMetadataDir(directory)) {
			return
		}
		parent := filepath.Dir(directory)
		if directory == base || parent == directory {
			return
		}
		directory = parent
	}
}

func fileRecord(modelFile, baseDir string, multimodal *bool) *diskMetadataRecord {
	var found *diskMetadataRecord
	walkMetadataDirs(modelFile, baseDir, func(relPath string, doc *diskMetadataDoc) bool {
		found = recordForFile(doc, relPath, multimodal)
		return found != nil
	})
	return found
}

func fileKinds(modelFile, baseDir string) map[string]bool {
	var kinds map[string]bool
	walkMetadataDirs(modelFile, baseDir, func(relPath string, doc *diskMetadataDoc) bool {
		kinds = recordedKinds(doc, relPath)
		return len(kinds) > 0
	})
	if kinds == nil {
		return map[string]bool{}
	}
	return kinds
}

func readMarker(path string) *downloadMarker {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return &downloadMarker{}
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(trimmed), &object); err != nil || object == nil {
		return &downloadMarker{ModelDirectory: trimmed}
	}
	marker := &downloadMarker{
		Handler:          stringField(object, "handler"),
		ModelsRepository: stringField(object, "models_repository"),
		ModelDirectory:   stringField(object, "model_directory"),
		ModelURL:         stringField(object, "model_url"),
	}
	marker.SizeMB = floatField(object, "size_mb")
	if patterns, ok := object["file_patterns"].([]any); ok {
		for _, pattern := range patterns {
			if value, ok := pattern.(string); ok {
				marker.FilePatterns = append(marker.FilePatterns, value)
			}
		}
	}
	return marker
}

func stringField(object map[string]any, key string) string {
	value, _ := object[key].(string)
	return value
}

func floatField(object map[string]any, key string) *float64 {
	switch value := object[key].(type) {
	case float64:
		return &value
	case float32:
		v := float64(value)
		return &v
	case int:
		v := float64(value)
		return &v
	case int64:
		v := float64(value)
		return &v
	}
	return nil
}

func markerIsMultimodal(marker *downloadMarker) bool {
	if marker == nil {
		return false
	}
	return slices.ContainsFunc(marker.FilePatterns, func(pattern string) bool {
		return strings.Contains(pattern, mmprojSubstring)
	})
}

func markerCoversFile(marker *downloadMarker, filename string) bool {
	if marker == nil {
		return false
	}
	if len(marker.FilePatterns) == 0 {
		return true
	}
	for _, pattern := range marker.FilePatterns {
		if matched, err := filepath.Match(pattern, filename); err == nil && matched {
			return true
		}
	}
	return false
}

func llamaCppNameFromMarker(marker *downloadMarker, root string) string {
	if marker == nil {
		return filepath.Base(strings.TrimRight(root, string(filepath.Separator)))
	}
	if marker.ModelURL != "" {
		name := marker.ModelURL
		if before, _, found := strings.Cut(name, "?"); found {
			name = before
		}
		name = strings.TrimRight(name, "/")
		if idx := strings.LastIndex(name, "/"); idx >= 0 {
			name = name[idx+1:]
		}
		if value, ok := strings.CutSuffix(name, ".gguf"); ok {
			name = value
		}
		if name != "" {
			return name
		}
	}
	if marker.ModelDirectory != "" {
		return filepath.Base(strings.TrimRight(marker.ModelDirectory, "/"))
	}
	return filepath.Base(strings.TrimRight(root, string(filepath.Separator)))
}

func ggufBasename(modelURL string) string {
	if modelURL == "" {
		return ""
	}
	if before, _, found := strings.Cut(modelURL, "?"); found {
		modelURL = before
	}
	modelURL = strings.TrimRight(modelURL, "/")
	segment := modelURL
	if idx := strings.LastIndex(segment, "/"); idx >= 0 {
		segment = segment[idx+1:]
	}
	if idx := strings.LastIndex(segment, ":"); idx >= 0 {
		segment = segment[idx+1:]
	}
	if !strings.HasSuffix(segment, ".gguf") {
		return ""
	}
	return segment
}

func ggufModelName(relPath string, record *diskMetadataRecord) string {
	if record != nil && record.ModelOrigin == userListingOrigin {
		return strings.TrimSuffix(relPath, ".gguf")
	}
	return strings.TrimSuffix(filepath.Base(relPath), ".gguf")
}

func getModelSubdir(modelsRepository string) string {
	if idx := strings.LastIndex(modelsRepository, "/models/"); idx >= 0 {
		return modelsRepository[idx+len("/models/"):]
	}
	if value, ok := strings.CutPrefix(modelsRepository, "models/"); ok {
		return value
	}
	return modelsRepository
}

func modelSearchDir(modelsRepository, modelsBaseDir string) string {
	subdir := getModelSubdir(modelsRepository)
	if subdir == "" {
		return modelsBaseDir
	}
	return filepath.Join(modelsBaseDir, subdir)
}

func buildModelDirectory(variables map[string]string) string {
	modelName := variables["model_name"]
	modelType := variables["model_type"]
	quantization := variables["quantization"]
	chipset := variables["chipset"]
	if modelName == "" || modelType == "" || quantization == "" || chipset == "" {
		return ""
	}
	return modelName + "-" + modelType + "-" + quantization + "-" + chipset
}

func resolveModelDirectory(variables map[string]string) string {
	if directory := variables["model_directory"]; directory != "" {
		return directory
	}
	if directory := buildModelDirectory(variables); directory != "" {
		return directory
	}
	modelName := variables["model_name"]
	return strings.TrimSuffix(modelName, filepath.Ext(modelName))
}

func isBookkeepingName(name string) bool {
	return name == downloadMarkerName || strings.HasPrefix(name, bookkeepingPrefix)
}

func hasModelContent(path string) bool {
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return true
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		return !isBookkeepingName(entry.Name())
	})
}

func checkModelExists(modelsRepository, modelsBaseDir, modelDirectory string) (bool, string) {
	if modelDirectory == "" {
		return false, ""
	}
	searchDir := modelSearchDir(modelsRepository, modelsBaseDir)
	fullPath := filepath.Join(searchDir, modelDirectory)
	entries, err := os.ReadDir(searchDir)
	if err != nil {
		return false, fullPath
	}
	for _, entry := range entries {
		if entry.Name() == modelDirectory {
			return hasModelContent(fullPath), fullPath
		}
	}
	normalized := strings.ReplaceAll(modelDirectory, "-", "_")
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, modelDirectory) ||
			strings.HasPrefix(strings.ReplaceAll(name, "-", "_"), normalized) {
			matched := filepath.Join(searchDir, name)
			return hasModelContent(matched), matched
		}
	}
	return false, fullPath
}

func modelIsDownloading(modelsRepository, modelsBaseDir, modelDirectory string) bool {
	if modelDirectory == "" {
		return false
	}
	searchDir := modelSearchDir(modelsRepository, modelsBaseDir)
	return readMarker(filepath.Join(searchDir, modelDirectory, downloadMarkerName)) != nil
}

func modelMetadataRecord(modelsBaseDir, modelsRepository, modelDirectory, modelID, matchedPath string, exists bool) *diskMetadataRecord {
	searchDir := modelSearchDir(modelsRepository, modelsBaseDir)
	if modelDirectory != "" {
		if doc := readMetadataDir(filepath.Join(searchDir, modelDirectory)); doc != nil {
			return recordForModelID(doc, modelID)
		}
	}
	if exists && matchedPath != "" {
		dir := matchedPath
		if info, err := os.Stat(matchedPath); err == nil && !info.IsDir() {
			dir = filepath.Dir(matchedPath)
		}
		if doc := readMetadataDir(dir); doc != nil {
			return recordForModelID(doc, modelID)
		}
	}
	return nil
}

func pathSizeBytes(path string) *int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return nil
	}
	if info.Mode().IsRegular() {
		size := info.Size()
		return &size
	}
	if !info.IsDir() {
		return nil
	}
	var total int64
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if isBookkeepingName(entry.Name()) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			switch {
			case info.Mode().IsRegular():
				total += info.Size()
			case info.IsDir():
				walk(filepath.Join(dir, entry.Name()))
			}
		}
	}
	walk(path)
	return &total
}

func pathsSizeBytes(paths ...string) *int64 {
	if len(paths) == 0 {
		return nil
	}
	var total int64
	for _, path := range paths {
		size := pathSizeBytes(path)
		if size == nil {
			return nil
		}
		total += *size
	}
	return &total
}

func sizeMBFromBytes(bytes *int64) *float64 {
	if bytes == nil {
		return nil
	}
	mb := math.Round(float64(*bytes)/(1024*1024)*100) / 100
	return &mb
}

func runtimeForHandler(handler string) string {
	switch handler {
	case aiHubHandler:
		return "qnn"
	case edgeImpulseHandler:
		return "edge-impulse-sdk"
	case hfHandler:
		return "llamacpp"
	default:
		return ""
	}
}

func hfRepoID(modelURL string) string {
	modelURL = strings.TrimSpace(modelURL)
	if modelURL == "" {
		return ""
	}
	if strings.Contains(modelURL, "://") {
		parsed, err := url.Parse(modelURL)
		if err != nil || !strings.EqualFold(parsed.Hostname(), "huggingface.co") {
			return ""
		}
		path, err := url.PathUnescape(parsed.EscapedPath())
		if err != nil {
			path = parsed.Path
		}
		segments := strings.Split(strings.Trim(path, "/"), "/")
		repo := make([]string, 0, 2)
		for _, segment := range segments {
			if segment == "blob" || segment == "resolve" {
				break
			}
			repo = append(repo, segment)
		}
		if len(repo) == 0 || len(repo) > 2 || slices.Contains(repo, "") {
			return ""
		}
		return strings.Join(repo, "/")
	}
	parts := strings.Split(modelURL, ":")
	if len(parts) < 2 {
		return ""
	}
	if len(parts) == 2 {
		return parts[0]
	}
	for i := len(parts) - 1; i >= 1; i-- {
		if strings.Contains(parts[i], "/") {
			return parts[i]
		}
	}
	return parts[1]
}

func hfPublisher(modelURL, modelDirectory string) string {
	repoID := hfRepoID(modelURL)
	if repoID == "" {
		repoID = strings.Trim(modelDirectory, "/")
	}
	owner, _, found := strings.Cut(repoID, "/")
	if !found || owner == "" {
		return ""
	}
	return owner
}

func modelPublisher(handler, metadataOverride, modelURL, modelDirectory string) string {
	if metadataOverride != "" {
		return metadataOverride
	}
	switch handler {
	case aiHubHandler:
		return "qualcomm-ai-hub"
	case edgeImpulseHandler:
		return "edge-impulse"
	case hfHandler:
		return hfPublisher(modelURL, modelDirectory)
	default:
		return ""
	}
}

func scannedPublisher(record *diskMetadataRecord, marker *downloadMarker, relDir string) string {
	if record != nil {
		inputs := record.inputStrings()
		if publisher := modelPublisher(hfHandler, "", inputs["model_url"], inputs["model_directory"]); publisher != "" {
			return publisher
		}
	}
	if marker != nil {
		if publisher := modelPublisher(hfHandler, "", marker.ModelURL, marker.ModelDirectory); publisher != "" {
			return publisher
		}
	}
	return modelPublisher(hfHandler, "", "", relDir)
}

func declarationCovers(declaration ggufDeclaration, relDir, filename string, multimodal bool) bool {
	if declaration.multimodal != multimodal {
		return false
	}
	if relDir != declaration.directory && !strings.HasPrefix(relDir, declaration.directory+"/") {
		return false
	}
	return declaration.filename == "" || declaration.filename == filename
}

func declaredGGUFDeclarations(known []AIModel) []ggufDeclaration {
	var declarations []ggufDeclaration
	seen := map[ggufDeclaration]bool{}
	for _, model := range known {
		if model.Origin != CuratedOrigin || model.Deployment == nil {
			continue
		}
		for _, platformEntry := range model.Deployment.Variables {
			names := slices.Sorted(maps.Keys(platformEntry))
			for _, name := range names {
				variables := platformEntry[name].Variables
				if getModelSubdir(variables["models_repository"]) != llamacppRepoSubdir {
					continue
				}
				directory := strings.Trim(variables["model_directory"], "/")
				if directory == "" {
					continue
				}
				declaration := ggufDeclaration{
					directory:  directory,
					filename:   ggufBasename(variables["model_url"]),
					modelID:    model.ID,
					multimodal: variables["model_mmproj_url"] != "",
				}
				if !seen[declaration] {
					seen[declaration] = true
					declarations = append(declarations, declaration)
				}
			}
		}
	}
	return declarations
}

func declaredModelID(declarations []ggufDeclaration, relDir, filename string, mergedIDs map[string]bool, multimodal bool) string {
	for _, declaration := range declarations {
		if mergedIDs[declaration.modelID] {
			continue
		}
		if declarationCovers(declaration, relDir, filename, multimodal) {
			return declaration.modelID
		}
	}
	return ""
}

func findLlamaCppModels(modelsBaseDir string, declarations []ggufDeclaration) []scannedModel {
	llamacppDir := filepath.Join(modelsBaseDir, llamacppRepoSubdir)
	info, err := os.Stat(llamacppDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	var results []scannedModel
	var walk func(root string)
	walk = func(root string) {
		entries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		var dirs []string
		var ggufFiles []string
		for _, entry := range entries {
			if entry.IsDir() {
				dirs = append(dirs, filepath.Join(root, entry.Name()))
				continue
			}
			if strings.HasSuffix(entry.Name(), ".gguf") {
				ggufFiles = append(ggufFiles, entry.Name())
			}
		}
		slices.Sort(ggufFiles)
		processLlamaCppDir(root, llamacppDir, modelsBaseDir, ggufFiles, declarations, &results)
		for _, dir := range dirs {
			walk(dir)
		}
	}
	walk(llamacppDir)
	return results
}

func processLlamaCppDir(
	root, llamacppDir, modelsBaseDir string,
	ggufFiles []string,
	declarations []ggufDeclaration,
	results *[]scannedModel,
) {
	marker := readMarker(filepath.Join(root, downloadMarkerName))
	if len(ggufFiles) == 0 && marker == nil {
		return
	}
	relDir, err := filepath.Rel(llamacppDir, root)
	if err != nil {
		relDir = ""
	}
	relDir = filepath.ToSlash(relDir)
	if relDir == "." {
		relDir = ""
	}
	mmprojPath := ""
	for _, file := range ggufFiles {
		if strings.Contains(file, mmprojSubstring) {
			mmprojPath = filepath.Join(root, file)
			break
		}
	}
	markerMultimodal := marker != nil && markerIsMultimodal(marker)
	markerListed := false

	for _, file := range ggufFiles {
		if strings.Contains(file, mmprojSubstring) {
			continue
		}
		fullPath := filepath.Join(root, file)
		relPath := file
		if relDir != "" {
			relPath = relDir + "/" + file
		}
		record := fileRecord(fullPath, llamacppDir, nil)
		kinds := fileKinds(fullPath, llamacppDir)
		candidates := []struct {
			multimodal bool
			files      []string
		}{{multimodal: false, files: []string{fullPath}}}
		if mmprojPath != "" {
			candidates = append(candidates, struct {
				multimodal bool
				files      []string
			}{multimodal: true, files: []string{fullPath, mmprojPath}})
		}
		for _, candidate := range candidates {
			downloading := marker != nil && slices.ContainsFunc(candidate.files, func(path string) bool {
				return markerCoversFile(marker, filepath.Base(path))
			})
			if downloading && candidate.multimodal == markerMultimodal {
				markerListed = true
			}
			kind := modelKindText
			if candidate.multimodal {
				kind = modelKindMultimodal
			}
			installed := !downloading && (len(kinds) == 0 || kinds[kind])
			modelName := ggufModelName(relPath, record)
			if record == nil && downloading {
				covered := slices.ContainsFunc(declarations, func(declaration ggufDeclaration) bool {
					return declarationCovers(declaration, relDir, file, candidate.multimodal)
				})
				if !covered {
					modelName = strings.TrimSuffix(relPath, ".gguf")
				}
			}
			if candidate.multimodal {
				modelName += multimodalSuffix
			}
			diskSizeMB := sizeMBFromBytes(pathsSizeBytes(candidate.files...))
			ownRecord := fileRecord(fullPath, llamacppDir, new(candidate.multimodal))
			if ownRecord == nil && !candidate.multimodal && kinds[modelKindText] {
				ownRecord = record
			}
			entry := handlerModelEntry{
				ID:          "llamacpp:" + modelName,
				Name:        modelName,
				Handler:     hfHandler,
				Runtime:     runtimeForHandler(hfHandler),
				Publisher:   scannedPublisher(ownRecord, markerIf(marker, downloading), relDir),
				ModelOrigin: userListingOrigin,
				Path:        fullPath,
				Installed:   installed,
				Downloading: downloading,
				Metadata:    ownRecord.entryMetadata(),
			}
			if installed && diskSizeMB != nil {
				entry.DiskSizeMB = diskSizeMB
			} else if downloading && marker != nil {
				entry.ModelSizeMB = marker.SizeMB
			}
			if candidate.multimodal {
				entry.Mmproj = mmprojPath
			}
			*results = append(*results, scannedModel{
				entry:      entry,
				relDir:     relDir,
				filename:   file,
				multimodal: candidate.multimodal,
			})
		}
	}

	if marker == nil || markerListed {
		return
	}
	modelName := llamaCppNameFromMarker(marker, root)
	filename := ggufBasename(marker.ModelURL)
	covered := slices.ContainsFunc(declarations, func(declaration ggufDeclaration) bool {
		return declarationCovers(declaration, relDir, filename, markerMultimodal)
	})
	if !covered && relDir != "" {
		modelName = relDir + "/" + modelName
	}
	if markerMultimodal {
		modelName += multimodalSuffix
	}
	var record *diskMetadataRecord
	if filename != "" {
		if markerMultimodal {
			record = fileRecord(filepath.Join(root, filename), llamacppDir, new(true))
		} else {
			record = fileRecord(filepath.Join(root, filename), llamacppDir, nil)
		}
	}
	entry := handlerModelEntry{
		ID:          "llamacpp:" + modelName,
		Name:        modelName,
		Handler:     hfHandler,
		Runtime:     runtimeForHandler(hfHandler),
		Publisher:   scannedPublisher(record, marker, relDir),
		ModelOrigin: userListingOrigin,
		Path:        root,
		Installed:   false,
		Downloading: true,
		ModelSizeMB: marker.SizeMB,
		Metadata:    record.entryMetadata(),
	}
	*results = append(*results, scannedModel{
		entry:      entry,
		relDir:     relDir,
		filename:   filename,
		multimodal: markerMultimodal,
	})
}

func markerIf(marker *downloadMarker, ok bool) *downloadMarker {
	if !ok {
		return nil
	}
	return marker
}

func variablesForModel(deployment *ModelDeployment, boardName string) map[string]string {
	if deployment == nil {
		return map[string]string{}
	}
	var first map[string]string
	hasFirst := false
	for _, platformEntry := range deployment.Variables {
		if boardName != "" {
			if cfg, ok := platformEntry[boardName]; ok {
				if cfg.Variables == nil {
					return map[string]string{}
				}
				return cfg.Variables
			}
		}
		if !hasFirst {
			names := slices.Sorted(maps.Keys(platformEntry))
			if len(names) > 0 {
				first = platformEntry[names[0]].Variables
				hasFirst = true
			}
		}
	}
	if first == nil {
		return map[string]string{}
	}
	return first
}

func declaredModelSizeMB(model AIModel) *float64 {
	value, ok := model.Metadata["model_size_mb"]
	if !ok {
		return nil
	}
	var size float64
	if _, err := fmt.Sscan(value, &size); err != nil {
		return nil
	}
	return &size
}

func catalogEntryForModel(model AIModel, modelsBaseDir, boardName string) handlerModelEntry {
	deployment := model.Deployment
	handler := deployment.Handler
	entry := handlerModelEntry{
		ID:          model.ID,
		Name:        model.Name,
		Handler:     handler,
		Runtime:     runtimeForHandler(handler),
		ModelOrigin: builtInOriginListing,
		ModelSizeMB: declaredModelSizeMB(model),
	}
	if deployment.PreLoaded {
		entry.Publisher = modelPublisher(handler, model.Metadata["model_publisher"], "", "")
		entry.Installed = true
		return entry
	}
	variables := variablesForModel(deployment, boardName)
	modelDirectory := resolveModelDirectory(variables)
	modelsRepository := variables["models_repository"]
	entry.Publisher = modelPublisher(handler, model.Metadata["model_publisher"], variables["model_url"], variables["model_directory"])
	exists, matchedPath := checkModelExists(modelsRepository, modelsBaseDir, modelDirectory)
	downloading := modelIsDownloading(modelsRepository, modelsBaseDir, modelDirectory)
	installed := exists && !downloading
	entry.Installed = installed
	entry.Downloading = downloading
	if exists {
		entry.Path = matchedPath
	}
	if installed {
		entry.DiskSizeMB = sizeMBFromBytes(pathSizeBytes(matchedPath))
	}
	record := modelMetadataRecord(modelsBaseDir, modelsRepository, modelDirectory, model.ID, matchedPath, exists)
	entry.Metadata = record.entryMetadata()
	return entry
}

func buildDiskListing(modelsBaseDir, boardName string, known []AIModel) []handlerModelEntry {
	if modelsBaseDir == "" {
		return nil
	}
	declarations := declaredGGUFDeclarations(known)
	var entries []handlerModelEntry
	byID := map[string]int{}
	for _, model := range known {
		if model.Origin != CuratedOrigin || model.Deployment == nil {
			continue
		}
		entry := catalogEntryForModel(model, modelsBaseDir, boardName)
		byID[entry.ID] = len(entries)
		entries = append(entries, entry)
	}

	mergedIDs := map[string]bool{}
	for _, scanned := range findLlamaCppModels(modelsBaseDir, declarations) {
		declaredID := declaredModelID(declarations, scanned.relDir, scanned.filename, mergedIDs, scanned.multimodal)
		if declaredID != "" {
			if index, ok := byID[declaredID]; ok {
				mergedIDs[declaredID] = true
				existing := &entries[index]
				existing.Installed = scanned.entry.Installed
				existing.Downloading = scanned.entry.Downloading
				if scanned.entry.Path != "" {
					existing.Path = scanned.entry.Path
				}
				existing.DiskSizeMB = scanned.entry.DiskSizeMB
				if scanned.entry.Mmproj != "" {
					existing.Mmproj = scanned.entry.Mmproj
				}
				if scanned.entry.Metadata != nil && existing.Metadata == nil {
					existing.Metadata = scanned.entry.Metadata
				}
				continue
			}
		}
		entry := scanned.entry
		if _, exists := byID[entry.ID]; exists {
			qualified := entry.Name
			if scanned.relDir != "" {
				qualified = scanned.relDir + "/" + entry.Name
			}
			entry.Name = qualified
			entry.ID = "llamacpp:" + qualified
		}
		byID[entry.ID] = len(entries)
		entries = append(entries, entry)
	}
	return entries
}

func (m *ModelsIndex) listingFromDisk(known []AIModel) []AIModel {
	var entries []handlerModelEntry
	if m.modelsDir != nil {
		entries = buildDiskListing(m.modelsDir.String(), m.plat.BoardName, known)
	}
	return mergeListingEntries(m.Handlers, known, entries)
}
