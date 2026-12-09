// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"

	rpc "github.com/arduino/arduino-cli/rpc/cc/arduino/cli/commands/v1"
	"github.com/arduino/go-paths-helper"

	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// This file, in the build folder, keeps the fingerprint of the last sketch build.
const sketchFingerprintFileName = "fingerprint.json"

type sketchFingerprintRecord struct {
	Hash string `json:"hash"`
	// Artifacts are the outputs of the build, each of which must still exist to skip it.
	Artifacts []string `json:"artifacts"`
}

// uploadUnchangedSketch uploads the last build of the sketch, without the compile, if the
// sketch did not change since that build. It tells if it uploaded the sketch. The upload
// always runs: the microcontroller can have been flashed by another host.
func uploadUnchangedSketch(ctx context.Context, platform platform.Platform, sketchPath, buildPath *paths.Path, w io.Writer) (bool, error) {
	// An instance without the sketch profile is quick to initialize, and enough to upload.
	srv, inst, err := initializeArduinoCli(ctx, nil, w)
	if err != nil {
		slog.Debug("cannot check the sketch fingerprint", slog.String("error", err.Error()))
		return false, nil
	}
	defer func() {
		_, _ = srv.Destroy(ctx, &rpc.DestroyRequest{Instance: inst})
	}()

	boardInfo, err := srv.BoardDetails(ctx, &rpc.BoardDetailsRequest{Instance: inst, Fqbn: platform.FQBN})
	if err != nil {
		slog.Debug("cannot check the sketch fingerprint", slog.String("error", err.Error()))
		return false, nil
	}
	fqbn, useLegacyFlashToRam := sketchFQBN(platform, boardMenuOptions(boardInfo))
	hash := sketchBuildFingerprint(ctx, srv, sketchPath, fqbn, useLegacyFlashToRam, boardInfo.GetVersion())
	if hash == "" || !sketchBuildUpToDate(buildPath, hash) {
		return false, nil
	}

	_, _ = w.Write([]byte("The sketch did not change since its last build: skipping the compile\n"))
	return true, uploadSketch(ctx, srv, inst, sketchPath, buildPath, useLegacyFlashToRam, fqbn, w)
}

// sketchFQBN is the FQBN to build the sketch with, and if the sketch is flashed to RAM
// in the legacy way.
func sketchFQBN(platform platform.Platform, menuOptions MenuOptions) (string, bool) {
	fqbn := platform.FQBN
	if menuOptions.Has(WaitForApp) {
		fqbn += ":" + WaitForApp.String()
	}
	return fqbn, !menuOptions.Has(WaitForApp) && platform.SupportFlashToRam()
}

// sketchBuildFingerprint is the fingerprint of the sketch build, or "" when the fingerprint
// does not cover the sketch or cannot be computed.
func sketchBuildFingerprint(ctx context.Context, srv rpc.ArduinoCoreServiceServer, sketchPath *paths.Path, fqbn string, flashToRAM bool, platformVersion string) string {
	sketchResp, err := srv.LoadSketch(ctx, &rpc.LoadSketchRequest{SketchPath: sketchPath.String()})
	if err != nil || !canSkipSketchBuild(sketchResp.GetSketch().GetDefaultProfile()) {
		return ""
	}
	hash, err := sketchFingerprint(sketchPath, fqbn, flashToRAM, platformVersion)
	if err != nil {
		slog.Debug("cannot compute the sketch fingerprint", slog.String("error", err.Error()))
		return ""
	}
	return hash
}

// canSkipSketchBuild tells if the build of the sketch can be skipped when it did not change.
// The fingerprint does not cover the corner cases: a platform that the profile pins, which
// only an instance initialized with the profile has, and local libraries, which can be
// outside of the sketch folder.
func canSkipSketchBuild(profile *rpc.SketchProfile) bool {
	if profile == nil {
		return false
	}
	for _, p := range profile.GetPlatforms() {
		if p.GetVersion() != "" {
			return false
		}
	}
	for _, lib := range profile.GetLibraries() {
		if lib.GetLocalLibrary() != nil {
			return false
		}
	}
	return true
}

// sketchFingerprint is the hash of the inputs of the sketch build: the content of the sketch
// files, the FQBN, the flash mode and the version of the platform. It never uses the
// modification time of the files: the clock of the board can lag after a boot.
func sketchFingerprint(sketchPath *paths.Path, fqbn string, flashToRAM bool, platformVersion string) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "fqbn=%s\nflash_to_ram=%t\nplatform=%s\n", fqbn, flashToRAM, platformVersion)

	files, err := sketchPath.ReadDirRecursive()
	if err != nil {
		return "", fmt.Errorf("cannot read the sketch folder: %w", err)
	}
	files.FilterOutDirs()
	files.Sort()
	for _, file := range files {
		content, err := file.ReadFile()
		if err != nil {
			return "", fmt.Errorf("cannot read %s: %w", file, err)
		}
		relative, err := file.RelFrom(sketchPath)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s=%x\n", relative, sha256.Sum256(content))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sketchBuildUpToDate tells if the build in buildPath was made from inputs with this hash,
// and if its artifacts are still there.
func sketchBuildUpToDate(buildPath *paths.Path, hash string) bool {
	data, err := buildPath.Join(sketchFingerprintFileName).ReadFile()
	if err != nil {
		return false
	}
	var record sketchFingerprintRecord
	if json.Unmarshal(data, &record) != nil || record.Hash != hash || len(record.Artifacts) == 0 {
		return false
	}
	for _, artifact := range record.Artifacts {
		if !buildPath.Join(artifact).Exist() {
			return false
		}
	}
	return true
}

// saveSketchFingerprint records the hash of the inputs of a successful build, with the
// artifacts that it wrote in buildPath: the files named after the sketch.
func saveSketchFingerprint(buildPath, sketchPath *paths.Path, hash string) error {
	entries, err := buildPath.ReadDir()
	if err != nil {
		return err
	}
	entries.FilterOutDirs()
	prefix := sketchPath.Base() + ".ino."
	record := sketchFingerprintRecord{Hash: hash}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Base(), prefix) {
			record.Artifacts = append(record.Artifacts, entry.Base())
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return fatomic.WriteFile(buildPath.Join(sketchFingerprintFileName).String(), data, 0o644)
}

func removeSketchFingerprint(buildPath *paths.Path) error {
	return buildPath.Join(sketchFingerprintFileName).RemoveAll()
}
