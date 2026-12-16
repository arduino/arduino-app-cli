// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package modelsindex

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
)

const compatibleMetadataFileName = ".arduino_metadata.yaml"

type compatibleMetadataRecord struct {
	ModelID     string         `yaml:"model_id"`
	ModelOrigin string         `yaml:"model_origin"`
	Handler     string         `yaml:"handler"`
	Inputs      map[string]any `yaml:"inputs"`
	Files       []string       `yaml:"files"`
}

type compatibleMetadataDoc struct {
	Models []compatibleMetadataRecord `yaml:"models"`
}

func (r *compatibleMetadataRecord) metadata() *entryMetadata {
	if r == nil {
		return nil
	}
	inputs := make(map[string]string, len(r.Inputs))
	for key, value := range r.Inputs {
		inputs[key] = fmt.Sprint(value)
	}
	return &entryMetadata{ModelID: r.ModelID, Handler: r.Handler, Inputs: inputs}
}

func readCompatibleMetadata(dir string) *compatibleMetadataDoc {
	data, err := os.ReadFile(filepath.Join(dir, compatibleMetadataFileName))
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("cannot read model metadata", "dir", dir, "err", err)
		}
		return nil
	}
	var doc compatibleMetadataDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		slog.Warn("cannot parse model metadata", "dir", dir, "err", err)
		return nil
	}
	return &doc
}

func compatibleRecords(doc *compatibleMetadataDoc) []*compatibleMetadataRecord {
	if doc == nil {
		return nil
	}
	records := make([]*compatibleMetadataRecord, 0, len(doc.Models))
	for i := range doc.Models {
		records = append(records, &doc.Models[i])
	}
	return records
}

func compatibleRecordFiles(record *compatibleMetadataRecord) []string {
	if record == nil {
		return nil
	}
	return record.Files
}

func compatibleMainFiles(files []string) []string {
	main := make([]string, 0, len(files))
	for _, file := range files {
		if !strings.Contains(filepath.Base(file), "mmproj") {
			main = append(main, file)
		}
	}
	return main
}

func compatibleNamesFile(record *compatibleMetadataRecord, relPath string) bool {
	if record == nil {
		return false
	}
	name := filepath.Base(relPath)
	for _, file := range compatibleRecordFiles(record) {
		if file == relPath || filepath.Base(file) == name {
			return true
		}
	}
	return false
}

func compatibleRecordKinds(record *compatibleMetadataRecord) map[string]bool {
	files := compatibleRecordFiles(record)
	main := compatibleMainFiles(files)
	if len(main) == len(files) {
		return map[string]bool{"text": true}
	}
	if strings.HasSuffix(record.ModelID, "-multimodal") {
		return map[string]bool{"multimodal": true}
	}
	return map[string]bool{"text": true, "multimodal": true}
}

func compatibleRecordedKinds(doc *compatibleMetadataDoc, relPath string) map[string]bool {
	kinds := map[string]bool{}
	for _, record := range compatibleRecords(doc) {
		if !compatibleNamesFile(record, relPath) {
			continue
		}
		for kind := range compatibleRecordKinds(record) {
			kinds[kind] = true
		}
	}
	return kinds
}

func compatibleRecordForFile(doc *compatibleMetadataDoc, relPath string, multimodal *bool) *compatibleMetadataRecord {
	for _, record := range compatibleRecords(doc) {
		files := compatibleRecordFiles(record)
		namesProjector := len(compatibleMainFiles(files)) < len(files)
		if multimodal != nil && namesProjector != *multimodal {
			continue
		}
		if compatibleNamesFile(record, relPath) {
			return record
		}
	}
	return nil
}

func walkCompatibleMetadata(modelFile, baseDir string, visit func(relPath string, doc *compatibleMetadataDoc) bool) {
	path, err := filepath.Abs(modelFile)
	if err != nil {
		return
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return
	}
	directory := filepath.Dir(path)
	for {
		rel, err := filepath.Rel(directory, path)
		if err != nil {
			return
		}
		if visit(filepath.ToSlash(rel), readCompatibleMetadata(directory)) {
			return
		}
		parent := filepath.Dir(directory)
		if directory == base || parent == directory {
			return
		}
		directory = parent
	}
}

func compatibleFileRecord(modelFile, baseDir string, multimodal *bool) *compatibleMetadataRecord {
	var found *compatibleMetadataRecord
	walkCompatibleMetadata(modelFile, baseDir, func(relPath string, doc *compatibleMetadataDoc) bool {
		found = compatibleRecordForFile(doc, relPath, multimodal)
		return found != nil
	})
	return found
}

func compatibleFileKinds(modelFile, baseDir string) map[string]bool {
	var kinds map[string]bool
	walkCompatibleMetadata(modelFile, baseDir, func(relPath string, doc *compatibleMetadataDoc) bool {
		kinds = compatibleRecordedKinds(doc, relPath)
		return len(kinds) > 0
	})
	if kinds == nil {
		return map[string]bool{}
	}
	return kinds
}

func compatibleGGUFName(relPath string, record *compatibleMetadataRecord) string {
	if record != nil && record.ModelOrigin == "user" {
		return strings.TrimSuffix(relPath, ".gguf")
	}
	return strings.TrimSuffix(filepath.Base(relPath), ".gguf")
}

func findCompatibleLlamaCppEntries(modelsBaseDir string) []handlerModelEntry {
	llamacppDir := filepath.Join(modelsBaseDir, "llamacpp")
	info, err := os.Stat(llamacppDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	var entries []handlerModelEntry
	var walk func(root string)
	walk = func(root string) {
		dirEntries, err := os.ReadDir(root)
		if err != nil {
			return
		}
		var dirs []string
		var ggufFiles []string
		for _, entry := range dirEntries {
			if entry.IsDir() {
				dirs = append(dirs, filepath.Join(root, entry.Name()))
				continue
			}
			if strings.HasSuffix(entry.Name(), ".gguf") {
				ggufFiles = append(ggufFiles, entry.Name())
			}
		}
		slices.Sort(ggufFiles)
		entries = append(entries, compatibleEntriesInDir(root, llamacppDir, ggufFiles)...)
		for _, dir := range dirs {
			walk(dir)
		}
	}
	walk(llamacppDir)
	return entries
}

func compatibleEntriesInDir(root, llamacppDir string, ggufFiles []string) []handlerModelEntry {
	if len(ggufFiles) == 0 {
		return nil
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
		if strings.Contains(file, "mmproj") {
			mmprojPath = filepath.Join(root, file)
			break
		}
	}
	var entries []handlerModelEntry
	for _, file := range ggufFiles {
		if strings.Contains(file, "mmproj") {
			continue
		}
		fullPath := filepath.Join(root, file)
		relPath := file
		if relDir != "" {
			relPath = relDir + "/" + file
		}
		record := compatibleFileRecord(fullPath, llamacppDir, nil)
		kinds := compatibleFileKinds(fullPath, llamacppDir)
		candidates := []bool{false}
		if mmprojPath != "" {
			candidates = append(candidates, true)
		}
		for _, multimodal := range candidates {
			if record == nil {
				continue
			}
			modelName := compatibleGGUFName(relPath, record)
			if multimodal {
				modelName += "-multimodal"
			}
			ownRecord := compatibleFileRecord(fullPath, llamacppDir, new(multimodal))
			if ownRecord == nil && !multimodal && kinds["text"] {
				ownRecord = record
			}
			entry := handlerModelEntry{
				ID:          "llamacpp:" + modelName,
				Name:        modelName,
				Handler:     "hf-handler",
				ModelOrigin: "user",
				Path:        fullPath,
				Metadata:    ownRecord.metadata(),
			}
			if multimodal {
				entry.Mmproj = mmprojPath
			}
			entries = append(entries, entry)
		}
	}
	return entries
}

func (m *ModelsIndex) compatibleModelsOnDisk() []AIModel {
	known := m.loadDryModels()
	if m.modelsDir == nil || m.Handlers == nil {
		return known
	}
	seen := make(map[string]bool, len(known))
	for _, model := range known {
		seen[model.ID] = true
	}
	for _, entry := range findCompatibleLlamaCppEntries(m.modelsDir.String()) {
		if seen[entry.ID] {
			continue
		}
		model, ok := m.Handlers.userDownloadModel(entry)
		if !ok {
			continue
		}
		seen[model.ID] = true
		known = append(known, model)
	}
	return known
}
