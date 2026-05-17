// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package apt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"sync"

	"github.com/arduino/go-paths-helper"
	"go.bug.st/f"

	"github.com/arduino/arduino-app-cli/internal/orchestrator"
	"github.com/arduino/arduino-app-cli/internal/sudo"
	"github.com/arduino/arduino-app-cli/internal/update"
)

// Service for apt package management operations.
// It manages subscribers and publishes events to all of them.
type Service struct {
	lock sync.Mutex
}

func New() *Service {
	return &Service{}
}

// ListUpgradablePackages lists all upgradable packages using the `apt-get -s upgrade` command.
// It runs the `apt-get update` command before listing the packages to ensure the package list is up to date.
// It filters the packages using the provided matcher function.
// It returns a slice of UpgradablePackage or an error if the command fails.
func (s *Service) ListUpgradablePackages(ctx context.Context, matcher func(update.UpgradablePackage) bool) ([]update.UpgradablePackage, error) {
	s.lock.Lock()
	defer s.lock.Unlock()

	// Attempt to fix dpkg database in case an upgrade was interrupted in the middle.
	if err := runDpkgConfigureCommand(ctx); err != nil {
		slog.Warn("error running dpkg configure command, skipped", "error", err)
	}

	err := runAptUpdateCommand(ctx)
	if err != nil {
		return nil, err
	}

	// Probe the lock here so a held lock is reported now, instead of later in
	// Upgrade, where apt may block for a long time (e.g. lock::timeout=-1).
	if err := checkAptLockHeld(ctx); err != nil {
		return nil, err
	}

	pkgs, err := listUpgradablePackages(ctx, matcher)
	if err != nil {
		return nil, fmt.Errorf("failed to list upgradable packages: %w", err)
	}
	return pkgs, nil
}

// Progress milestones on a local 0-100 scale: the Manager rescales them to the
// slice of the whole update process this updater is responsible for. Most of the
// scale is reserved to the docker images download, by far the longest step.
const (
	aptUpgradeProgress       float32 = 0.0
	aptCacheCleanProgress    float32 = 25.0
	imagesDownloadProgress   float32 = 30.0
	imagesCleanupProgress    float32 = 90.0
	upgradeCompletedProgress float32 = 100.0
)

// UpgradePackages upgrades the specified packages using the `apt-get upgrade` command.
// It publishes events to subscribers during the upgrade process.
// It returns an error if the upgrade is already in progress or if the upgrade command fails.
func (s *Service) UpgradePackages(ctx context.Context, packages []update.PackageInfo, eventCB update.EventCallback) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	names := f.Map(packages, func(pkg update.PackageInfo) string {
		return pkg.Name
	})
	eventCB(update.NewDataEvent(update.StartEvent, "Upgrade is starting"))
	eventCB(update.NewProgressEvent("apt upgrade", aptUpgradeProgress))
	err := runAptUpgradeCommand(ctx, names, func(line string) { eventCB(update.NewDataEvent(update.UpgradeLineEvent, line)) })
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			eventCB(update.NewCancelEvent("Run upgrade operation canceled"))
			return nil
		}
		return err
	}

	eventCB(update.NewDataEvent(update.StartEvent, "apt cleaning cache is starting"))
	eventCB(update.NewProgressEvent("apt cache cleanup", aptCacheCleanProgress))
	err = runAptCleanCommand(ctx, func(line string) { eventCB(update.NewDataEvent(update.UpgradeLineEvent, line)) })
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			eventCB(update.NewCancelEvent("Run apt clean operation canceled"))
			return nil
		}
		return err
	}
	eventCB(update.NewProgressEvent("docker images download", imagesDownloadProgress))

	// Of the two sources reporting a progress, only docker can be trusted: it is
	// the fraction of the bytes of every image, and the total is known before the
	// download starts. The arduino one is per file, out of an unknown number of
	// them, so it is only logged.
	lastImagesProgress := imagesDownloadProgress
	handleInitResult := func(result orchestrator.InitResult) {
		if result.Type == orchestrator.InitResultProgress && result.Source == orchestrator.InitSourceDocker {
			if value := imagesDownloadBand(result.Percent); value > lastImagesProgress {
				lastImagesProgress = value
				eventCB(update.NewProgressEvent("docker images download", value))
			}
		}
		eventCB(update.NewDataEvent(update.UpgradeLineEvent, result.String()))
	}

	for result, err := range runSystemInit(ctx) {
		if err != nil {
			// In case of errors, including "out of disk space" erros, do a cleanup and then retry once.
			if errors.Is(ctx.Err(), context.Canceled) {
				eventCB(update.NewCancelEvent("Run system init operation canceled"))
				return nil
			}

			eventCB(update.NewDataEvent(update.UpgradeLineEvent, "Stop and destroy docker containers and images, to free up space ..."))
			streamCleanup := cleanupDockerContainers(ctx)
			for line, err := range streamCleanup {
				if err != nil {
					slog.Warn("Error during cleanup of container and images", "error", err)
				} else {
					eventCB(update.NewDataEvent(update.UpgradeLineEvent, line))
				}
			}

			// Try again to pull the docker containers.
			eventCB(update.NewDataEvent(update.UpgradeLineEvent, "Pulling the latest docker images (again) ..."))
			for result, err := range runSystemInit(ctx) {
				if err != nil {
					if errors.Is(ctx.Err(), context.Canceled) {
						eventCB(update.NewCancelEvent("Run system init operation canceled"))
						return nil
					}
					return fmt.Errorf("error pulling docker images: %w", err)
				}
				handleInitResult(result)
			}
		} else {
			handleInitResult(result)
		}
	}
	eventCB(update.NewProgressEvent("docker images cleanup", imagesCleanupProgress))
	// After pulling new images is completed, remove old images to free up space.
	eventCB(update.NewDataEvent(update.UpgradeLineEvent, "Cleanup docker containers and images, to remove old unused images"))
	streamCleanup := cleanupDockerContainers(ctx)
	for line, err := range streamCleanup {
		if err != nil {
			slog.Warn("Error during cleanup of container and images", "error", err)
		} else {
			eventCB(update.NewDataEvent(update.UpgradeLineEvent, line))
		}
	}
	// The 100% milestone is emitted here, and not left to the Manager, because the
	// deferred restart of the services runs before this function returns: needrestart
	// restarts the daemon itself, so anything broadcast after it would never reach
	// the subscribers.
	eventCB(update.NewProgressEvent("upgrade completed", upgradeCompletedProgress))
	return nil
}

// runDpkgConfigureCommand is need in case an upgrade was interrupted in the middle
// and the dpkg database is in an inconsistent state.
func runDpkgConfigureCommand(ctx context.Context) error {
	cmd, err := sudo.DpkgConfigure.Process()
	if err != nil {
		return err
	}
	if out, err := cmd.RunAndCaptureCombinedOutput(ctx); err != nil {
		return fmt.Errorf("error running dpkg configure command: %w: %s", err, out)
	}
	return nil
}

func runAptUpdateCommand(ctx context.Context) error {
	cmd, err := sudo.AptUpdate.Process()
	if err != nil {
		return err
	}

	if out, err := cmd.RunAndCaptureCombinedOutput(ctx); err != nil {
		if isAptLockHeldErr(string(out), err) {
			return update.NewLockHeldError(fmt.Errorf("error running apt-get update command: %w: %s", err, out))
		}
		return fmt.Errorf("error running apt-get update command: %w: %s", err, out)
	}

	return nil
}

func isAptLockHeldErr(out string, err error) bool {
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != 100 {
		return false
	}

	var aptLockFiles = []string{
		"/var/lib/dpkg/lock-frontend",
		"/var/lib/dpkg/lock",
		"/var/lib/apt/lists/lock",
		"/var/cache/apt/archives/lock",
	}

	for _, f := range aptLockFiles {
		if strings.Contains(out, f) {
			return true
		}
	}

	return false
}

// checkAptLockHeld probes whether the dpkg lock is held by another process
// by running an apt-get install for a package that does not exist.
func checkAptLockHeld(ctx context.Context) error {
	cmd, err := sudo.AptLockProbe.Process()
	if err != nil {
		return err
	}
	out, err := cmd.RunAndCaptureCombinedOutput(ctx)
	// The probe never succeeds: apt exits 100 on the missing package. Anything
	// else, a sudo denial included, means it never reached apt.
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != 100 {
		slog.Warn("apt lock probe did not run", "error", err, "output", string(out))
		return nil
	}
	// The lock file path is in the message, so the match survives a translated apt.
	if strings.Contains(strings.ToLower(string(out)), "lock") {
		return update.NewLockHeldError(fmt.Errorf("%w: %s", err, out))
	}
	return nil
}

func runAptUpgradeCommand(ctx context.Context, names []string, onLine func(string)) error {
	aptOptions := []string{
		"-o", "Acquire::Retries=3",
		"-o", "Acquire::http::Timeout=30",
		"-o", "Acquire::https::Timeout=30",
		// A changed conffile must not open a prompt and stop the upgrade.
		"-o", "Dpkg::Options::=--force-confdef",
		"-o", "Dpkg::Options::=--force-confold",
	}
	// We allow downgrades because sometimes we need to force a specific patched version of a package.
	// Nothing is ever removed: every listed package installs on its own, so a removal means the plan changed.
	args := make([]string, 0, 2+len(aptOptions)+len(names))
	args = append(args, "--allow-downgrades", "--no-remove")
	args = append(args, aptOptions...)
	args = append(args, names...)

	cmd, err := sudo.AptUpgrade.Process(args...)
	if err != nil {
		return err
	}

	tail := tail{}
	w := orchestrator.NewCallbackWriter(func(line string) {
		onLine(line)
		tail.writeLine(line)
	})

	cmd.RedirectStderrTo(w)
	cmd.RedirectStdoutTo(w)

	if err := cmd.RunWithinContext(ctx); err != nil {
		tailString := tail.String()
		if isAptLockHeldErr(tailString, err) {
			return update.NewLockHeldError(fmt.Errorf("%w: %s", err, tailString))
		}
		return fmt.Errorf("%w: %s", err, tailString)
	}
	return nil
}

func runAptCleanCommand(ctx context.Context, onLine func(line string)) error {
	cmd, err := sudo.AptClean.Process()
	if err != nil {
		return err
	}

	tail := tail{}
	w := orchestrator.NewCallbackWriter(func(line string) {
		onLine(line)
		tail.writeLine(line)
	})

	cmd.RedirectStderrTo(w)
	cmd.RedirectStdoutTo(w)

	if err := cmd.RunWithinContext(ctx); err != nil {
		tailString := tail.String()
		if isAptLockHeldErr(tailString, err) {
			return update.NewLockHeldError(fmt.Errorf("%w: %s", err, tailString))
		}
		return fmt.Errorf("%w: %s", err, tailString)
	}
	return nil
}

func runSystemInit(ctx context.Context) iter.Seq2[orchestrator.InitResult, error] {
	return func(yield func(orchestrator.InitResult, error) bool) {
		cmd, err := paths.NewProcess(nil, "arduino-app-cli", "system", "init", "--format", "json-lines")
		if err != nil {
			_ = yield(orchestrator.InitResult{}, err)
			return
		}

		stdout := orchestrator.NewCallbackWriter(func(line string) {
			if !yield(parseSystemInitLine(line), nil) {
				if err := cmd.Kill(); err != nil {
					slog.Error("Failed to kill 'arduino-app-cli system init' command", slog.String("error", err.Error()))
				}
			}
		})
		cmd.RedirectStderrTo(stdout)
		cmd.RedirectStdoutTo(stdout)

		if err = cmd.RunWithinContext(ctx); err != nil {
			_ = yield(orchestrator.InitResult{}, err)
			return
		}
	}
}

func parseSystemInitLine(line string) orchestrator.InitResult {
	var result orchestrator.InitResult
	if err := json.Unmarshal([]byte(line), &result); err != nil || result.Type == "" {
		return orchestrator.InitResult{Type: orchestrator.InitResultLog, Message: line}
	}
	return result
}

// imagesDownloadBand maps the 0-100 percentage reported by `system init` onto the
// band of the local scale reserved to the images download. The percentage comes
// from another process, so it is clamped rather than trusted.
func imagesDownloadBand(percentage int) float32 {
	percentage = min(max(percentage, 0), 100)
	return imagesDownloadProgress + float32(percentage)/100.0*(imagesCleanupProgress-imagesDownloadProgress)
}

// Remove all stopped containers
func cleanupDockerContainers(ctx context.Context) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		cmd, err := paths.NewProcess(nil, "arduino-app-cli", "system", "cleanup")
		if err != nil {
			_ = yield("", err)
			return
		}

		stdout := orchestrator.NewCallbackWriter(func(line string) {
			if !yield(line, nil) {
				if err := cmd.Kill(); err != nil {
					slog.Error("Failed to kill 'arduino-app-cli system cleanup' command", slog.String("error", err.Error()))
				}
			}
		})
		cmd.RedirectStderrTo(stdout)
		cmd.RedirectStdoutTo(stdout)

		if err = cmd.RunWithinContext(ctx); err != nil {
			_ = yield("", err)
			return
		}
	}
}

// listUpgradablePackages returns the packages a dry-run upgrade would install:
// packages apt holds back as not installable are left out, an upgrade that needs a
// new dependency is kept in, and nothing is ever removed.
func listUpgradablePackages(ctx context.Context, matcher func(update.UpgradablePackage) bool) ([]update.UpgradablePackage, error) {
	simulateUpgrade, err := paths.NewProcess(nil, "apt-get", "-s", "upgrade", "--with-new-pkgs")
	if err != nil {
		return nil, err
	}

	out, err := simulateUpgrade.StdoutPipe()
	if err != nil {
		return nil, err
	}

	err = simulateUpgrade.Start()
	if err != nil {
		return nil, err
	}

	packages := parseSimulatedUpgradeOutput(out)

	if err := simulateUpgrade.WaitWithinContext(ctx); err != nil {
		return nil, err
	}

	filtered := f.Filter(packages, matcher)

	return filtered, nil
}

// parseSimulatedUpgradeOutput parses the `Inst` lines of the `apt-get -s upgrade` command.
// Example: Inst apt [2.0.10] (2.0.11 Ubuntu:20.04/focal-updates [amd64])
func parseSimulatedUpgradeOutput(r io.Reader) []update.UpgradablePackage {
	re := regexp.MustCompile(`^Inst ([^ :]+)(?::[^ ]+)?(?: \[([^\[\]]*)\])? \(([^ )]+)[^)]*?(?: \[([^\[\]]+)\])?\)`)

	res := []update.UpgradablePackage{}
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		matches := re.FindStringSubmatch(scanner.Text())
		if len(matches) == 0 {
			continue
		}

		pkg := update.UpgradablePackage{
			Type:         update.Debian,
			Name:         matches[1],
			ToVersion:    matches[3],
			Architecture: matches[4],
			FromVersion:  matches[2],
		}
		res = append(res, pkg)
	}
	return res
}

const defaultTailN = 10

// TODO: this is a good candidate for pkg folder. Example: pkg/io
type tail struct {
	lines []string
	n     int
	next  int
}

func (t *tail) writeLine(line string) {
	if t.n == 0 {
		t.n = defaultTailN
	}

	if t.next >= len(t.lines) {
		t.lines = append(t.lines, line)
	} else {
		t.lines[t.next] = line
	}
	t.next = (t.next + 1) % t.n
}

func (t *tail) String() string {
	if len(t.lines) == 0 {
		return ""
	}

	i := t.next
	if i >= len(t.lines) {
		i = 0
	}

	sb := strings.Builder{}
	for range len(t.lines) {
		_, _ = sb.WriteString(t.lines[i])
		_, _ = sb.WriteRune('\n')
		i = (i + 1) % t.n
	}

	return sb.String()
}
