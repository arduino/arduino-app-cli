// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/interpolation"
	"github.com/compose-spec/compose-go/v2/types"
	yaml "github.com/goccy/go-yaml"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// A compose template is what Provision.Resolve writes: it states what the app needs of
// a board by name, as {{ }} expressions, and of its environment as ${VAR}.
//
// The same rule holds for every compose file of an app, the ones written here and the
// brick and service composes copied next to them: a ${VAR} is substituted now, with what
// the app is wired with, unless VAR is a hostVariable, which stays a reference for the
// render step to answer on the board it runs on.

// exprPrefix marks a value the render step has to evaluate. Only what the resolve step
// writes carries it, so a value the app brings along — a brick variable holding a prompt
// template, an app name, a path — is left alone even when it contains {{ }}.
const exprPrefix = "x-arduino-expr:"

type bindOptions struct {
	CreateHostPath bool `yaml:"create_host_path" json:"create_host_path"`
}

func generateComposeTemplate(
	arduinoApp *app.ArduinoApp,
	genPath *paths.Path,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	pythonImage string,
	cfg config.Configuration,
	appEnv types.Mapping,
	platform platform.Platform,
	launcher bool,
) error {
	slog.Debug("Generating main compose file for the App")

	ports := make(map[string]struct{}, len(arduinoApp.Descriptor.Ports))
	for _, p := range arduinoApp.Descriptor.Ports {
		ports[fmt.Sprintf("%d:%d", p, p)] = struct{}{}
	}

	brickServices := make(map[string]servicesindex.Service)
	var composeFiles paths.PathList
	var brickMounts []volume
	services := make([]serviceInfo, 0, len(arduinoApp.Descriptor.Bricks))
	for _, brick := range arduinoApp.Descriptor.Bricks {
		idxBrick, found := bricksIndex.FindBrick(brick.ID, brick.Version)
		slog.Debug("Processing brick", slog.String("brick_id", brick.ID), slog.Bool("found", found))
		if !found {
			continue
		}

		if idxBrick.InstalledFromIndex() {
			mount, err := thirdPartyBrickMount(idxBrick, cfg.BricksDir())
			if err != nil {
				return err
			}
			brickMounts = append(brickMounts, mount)
		}

		// 1. Retrieve ports that we have to expose defined in the brick
		for _, p := range idxBrick.Ports {
			ports[fmt.Sprintf("%s:%s", p, p)] = struct{}{}
		}

		// 2. Retrieve the required singleton services
		matchingServices, err := idxBrick.GetMatchingService(bricksindex.BrickInstance{
			Model: cmp.Or(brick.Model, idxBrick.ModelName),
		})
		if err != nil {
			return fmt.Errorf("failed to get required services for brick %s: %w", brick.ID, err)
		}
		for _, id := range matchingServices {
			service, found := servicesIndex.FindServiceByID(id)
			if !found {
				slog.Debug("service required by brick not found or not available for current board", slog.String("service_id", id), slog.String("brick_id", brick.ID))
				continue
			}
			brickServices[id] = *service
		}

		// 3. Retrieve the brick_compose.yaml file.
		composeFilePath, ok := idxBrick.GetComposeFile()
		if !ok {
			continue
		}

		// 4. Retrieve the compose services names.
		svcs, err := extractServicesFromComposeFile(composeFilePath)
		if err != nil {
			return fmt.Errorf("brick %s: invalid compose file %s: %w", brick.ID, appRelative(composeFilePath, arduinoApp.FullPath), err)
		}

		if len(svcs) == 0 {
			continue
		}

		// 5. Retrieve the required devices that we have to mount
		slog.Debug("Brick config", slog.Bool("mount_devices_into_container", idxBrick.MountDevicesIntoContainer), slog.Any("ports", ports), slog.Any("required_devices", idxBrick.RequiredDevices))
		if idxBrick.MountDevicesIntoContainer {
			for i := range svcs {
				svcs[i].requireDevices = true
			}
		}

		composeFiles.AddIfMissing(composeFilePath)
		services = append(services, svcs...)
	}

	if len(arduinoApp.Descriptor.RequiredDevices) > 0 { // nolint:staticcheck
		slog.Warn("The 'required_devices' field is deprecated. Please move requirements to the specific 'bricks' section.")
	}

	// Add the singleton services compose files to the list of the brick compose files
	for _, s := range brickServices {
		serviceCompose, ok := s.GetComposeFile()
		if !ok {
			slog.Error("service compose not found", slog.String("service_id", s.ServiceID))
			continue
		}
		svcs, err := extractServicesFromComposeFile(serviceCompose)
		if err != nil {
			return fmt.Errorf("service %s: invalid compose file %s: %w", s.ServiceID, appRelative(serviceCompose, arduinoApp.FullPath), err)
		}
		composeFiles.AddIfMissing(serviceCompose)
		services = append(services, svcs...)
	}

	// The project name is not stated here: the render step names the app after the
	// path it is installed at, which a release build cannot know.
	var mainAppCompose struct {
		Include  []composeInclude `yaml:"include,omitempty"`
		Services map[string]any   `yaml:"services,omitempty"`
		Networks map[string]any   `yaml:"networks,omitempty"`
	}

	// The network carries the labels of its containers: a cleanup finds it once they
	// are gone.
	mainAppCompose.Networks = map[string]any{"default": map[string]any{
		"labels": map[string]string{
			DockerAppLabel:     "true",
			DockerAppPathLabel: appHomeRef,
		},
	}}

	includes, err := frozenComposeIncludes(composeFiles, arduinoApp.FullPath, genPath, cfg, appEnv)
	if err != nil {
		return err
	}
	mainAppCompose.Include = includes

	volumes := []any{
		volume{
			Type:   "bind",
			Source: appHomeRef,
			Target: "/app",
		},
		volume{
			Type:   "bind",
			Source: "/dev",
			Target: "/dev",
		},
	}
	for _, mount := range brickMounts {
		volumes = append(volumes, mount)
	}

	labels := map[string]string{
		DockerAppLabel:         "true",
		DockerAppMainLabel:     "true",
		DockerAppPathLabel:     appHomeRef,
		DockerAppLauncherLabel: "true",
	}

	environment := templateEnvironment(appEnv)
	command := []string{"launch"}
	if launcher {
		// Where the app launcher binds its control socket
		volumes = append(volumes, volume{
			Type:   "bind",
			Source: appRuntimeDirRef,
			Target: launcherSocketDir,
		})
	} else {
		// run.sh runs the app as the first process of the container, and the template
		// references nothing of the launcher: any daemon can render it.
		command = nil
		delete(labels, DockerAppLauncherLabel)
		delete(environment, appRuntimeDirVar)
	}

	// Mounted only where the board has them.
	optionalMounts := slices.Concat(
		[]string{"/run/udev:ro", "/run/user/1000/pipewire-0"},
		// camx CSI cameras are accessed through the cam_server socket and a host userspace library
		[]string{"/run/cam_server", "/usr/lib/libcamera_metadata.so.0.1.0"},
		// libfastrpc reads the board model here, to pick the DSP firmware of the board
		[]string{"/sys/firmware/devicetree/base/model:ro"},
		// The known locations of the DSP installation, at one path of ours: which of
		// them a board has depends on its distro.
		[]string{"/usr/share/qcom:/run/host-qcom:ro", "/usr/share/hexagon-dsp:/run/host-qcom:ro"},
		platform.Linux.BoardLeds.AsStrings(),
	)
	for _, mount := range optionalMounts {
		expr, err := mountExpr(mount)
		if err != nil {
			return err
		}
		volumes = append(volumes, expr)
	}

	// The required runtime sockets, at whichever of their paths the board has, and
	// the groups needed to access them.
	var runtimeGroupNames []string
	for _, runtime := range cfg.RequiredRuntimeCandidates() {
		for _, path := range runtime.Paths {
			expr, err := mountExpr(path)
			if err != nil {
				return err
			}
			volumes = append(volumes, expr)
		}
		if runtime.Group != "" && !slices.Contains(runtimeGroupNames, runtime.Group) {
			runtimeGroupNames = append(runtimeGroupNames, runtime.Group)
		}
	}

	groupNames := slices.Concat(
		[]string{"video", "audio", "render", "dialout"},
		runtimeGroupNames,              // access to the required runtime sockets
		[]string{"fastrpc", "dmaheap"}, // support for NPU
		[]string{"gpiod"},              // support GPIO access
		[]string{"arduino"},
	)

	// A service with a healthcheck is waited for, the others only have to be started.
	dependsOn := make(map[string]dependsOnCondition, len(services))
	for _, s := range services {
		if s.hasHealthcheck {
			dependsOn[s.name] = dependsOnCondition{
				Condition: "service_healthy",
			}
		} else {
			dependsOn[s.name] = dependsOnCondition{
				Condition: "service_started",
			}
		}
	}

	deviceDrivers := []string{"drm", "dma_heap", "media", "video4linux", "alsa", "ttyUSB", "ttyACM"}

	// The DSP is reached through the fastrpc nodes. They are misc devices, so a rule per
	// node, by number: the major they share, 10, also holds tun, fuse and the loop control.
	const fastrpcRules = exprPrefix + `{{ range deviceNumbers "misc" "fastrpc-*" }}c {{ . }} rmw{{ "\n" }}{{ end }}`

	cgroupRules := append(cgroupRuleExprs(deviceDrivers), fastrpcRules)

	mainAppCompose.Services = map[string]any{"main": service{
		Image:             pythonImage,
		Volumes:           volumes,
		Ports:             slices.Sorted(maps.Keys(ports)),
		Entrypoint:        "/run.sh",
		Command:           command,
		DependsOn:         dependsOn,
		User:              mainUserExpr,
		GroupAdd:          groupExprs(groupNames),
		DeviceCgroupRules: cgroupRules,
		SecurityOpt:       apparmorSecurityOpt(),
		ExtraHosts:        []string{"msgpack-rpc-router:host-gateway"},
		Labels:            labels,
		Environment:       environment,
		Logging: &logging{
			Driver: "json-file",
			Options: map[string]string{
				"max-size": "5m",
				"max-file": "2",
			},
		},
	},
	}

	// A compose file cannot declare a service it also includes, so the overrides of the
	// included services go in a template of their own.
	if err := writeOverrideTemplate(genPath, services, appEnv, cgroupRules, groupNames); err != nil {
		return err
	}

	// Write the main compose file
	data, err := yaml.Marshal(mainAppCompose)
	if err != nil {
		return err
	}
	mainTemplateFile := genPath.Join(app.MainTemplateFileName)
	if err := mainTemplateFile.WriteFile(data); err != nil {
		return err
	}

	// Done!
	return nil
}

// frozenComposeIncludes copies every brick and service compose next to the template it is
// included by, substituted, and is the include: list of that template. What a copy states
// no longer depends on the asset dir it came from, nor on the environment of whoever
// starts the app: only the host facts are left for the render step to answer.
func frozenComposeIncludes(composeFiles paths.PathList, appDir *paths.Path, genPath *paths.Path, cfg config.Configuration, appEnv types.Mapping) ([]composeInclude, error) {
	composesDir := genPath.Join("compose")
	// A leftover copy from a previous resolve would be included again if a brick that
	// was removed is added back with a compose of its own.
	if err := composesDir.RemoveAll(); err != nil {
		return nil, fmt.Errorf("failed to remove %s: %w", composesDir, err)
	}

	lookup := frozenLookup(cfg, appEnv)

	includes := make([]composeInclude, 0, len(composeFiles))
	for _, composeFile := range composeFiles {
		// The copy keeps the layout of the asset dir, of the installed bricks, or of the app for a
		// local brick. For a local brick, RelFrom answers a ../ chain and not an error.
		var projectDir string
		relPath, err := composeFile.RelFrom(cfg.AssetDir())
		if inside, _ := composeFile.IsInsideDir(cfg.BricksDir()); inside {
			brickDir, err := composeFile.Parent().RelFrom(cfg.BricksDir())
			if err != nil {
				return nil, fmt.Errorf("failed to resolve the folder of %s: %w", composeFile, err)
			}
			relPath = paths.New("third-party-bricks").JoinPath(brickDir).Join(composeFile.Base())
			// The relative paths of a third-party brick stay in its folder, wherever it is installed.
			if projectDir, err = thirdPartyBrickRef(composeFile.Parent(), cfg.BricksDir()); err != nil {
				return nil, err
			}
		} else if inside, _ := composeFile.IsInsideDir(cfg.AssetDir()); err != nil || !inside {
			brickDir, err := composeFile.Parent().RelFrom(appDir)
			if err != nil {
				return nil, fmt.Errorf("failed to resolve the folder of %s: %w", composeFile, err)
			}
			relPath = brickDir.Join(composeFile.Base())
			// The relative paths of a local brick stay in its folder, wherever the app is.
			projectDir = path.Join(appHomeRef, brickDir.String())
		}

		frozen, err := frozenCompose(composeFile, lookup)
		if err != nil {
			return nil, err
		}

		dst := composesDir.JoinPath(relPath)
		if err := dst.Parent().MkdirAll(); err != nil {
			return nil, fmt.Errorf("failed to create %s: %w", dst.Parent(), err)
		}
		if err := dst.WriteFile(frozen); err != nil {
			return nil, fmt.Errorf("failed to write %s: %w", dst, err)
		}

		// Relative: docker compose resolves an include from the project directory, the
		// one holding the template, so the app folder can be moved or shipped.
		include, err := dst.RelFrom(genPath)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve the include path of %s: %w", dst, err)
		}
		includes = append(includes, composeInclude{Path: include.String(), ProjectDirectory: projectDir})
	}
	return includes, nil
}

// composeInclude is the long form of an include: the relative paths of the file are
// resolved from ProjectDirectory, or from the folder of the file when it is empty.
type composeInclude struct {
	Path             string `yaml:"path"`
	ProjectDirectory string `yaml:"project_directory,omitempty"`
}

// appRelative is the path the editor of the app shows, absolute for a file outside it.
func appRelative(file *paths.Path, appDir *paths.Path) string {
	rel, err := file.RelFrom(appDir)
	if inside, _ := file.IsInsideDir(appDir); err != nil || !inside {
		return file.String()
	}
	return "./" + rel.String()
}

func frozenCompose(composeFile *paths.Path, lookup func(string) (string, bool)) ([]byte, error) {
	content, err := composeFile.ReadFile()
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", composeFile, err)
	}
	data, err := frozenYAML(content, lookup)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", composeFile, err)
	}
	return data, nil
}

// frozenLookup answers a ${VAR} of a file the resolve step freezes. A value goes in with
// its $ escaped.
func frozenLookup(cfg config.Configuration, appEnv types.Mapping) func(string) (string, bool) {
	return func(name string) (string, bool) {
		reference := "${" + name + "}"
		if value, set := appEnv[name]; set {
			// A secret is in appEnv as a reference to itself: it is read from app.yaml
			// by the render step only, so it must stay a reference here.
			if value == reference {
				return reference, true
			}
			return strings.ReplaceAll(value, "$", "$$"), true
		}
		// The registry is a fact of the cli: only the configuration reads its environment.
		if name == "DOCKER_REGISTRY_BASE" {
			return cfg.DockerRegistryBase(), true
		}
		// A variable no brick declares, LOG_LEVEL: answered by whoever resolves the app.
		value, set := os.LookupEnv(name)
		return strings.ReplaceAll(value, "$", "$$"), set
	}
}

// frozenYAML substitutes the ${VAR} expressions that lookup answers; a host fact stays a reference.
// The output is compose text: every $ escape of the input is kept.
func frozenYAML(content []byte, lookup func(string) (string, bool)) ([]byte, error) {
	// Interpolate turns $$ into $: doubled, a literal $$ is still $$ for the render step.
	content = bytes.ReplaceAll(content, []byte("$$"), []byte("$$$$"))
	// Escaped, a host fact comes out of Interpolate as written, default included.
	for name := range hostVariables {
		for _, end := range []string{"}", ":"} {
			content = bytes.ReplaceAll(content, []byte("${"+name+end), []byte("$${"+name+end))
		}
	}

	var document map[string]any
	if err := yaml.Unmarshal(content, &document); err != nil {
		return nil, fmt.Errorf("failed to parse: %w", err)
	}

	substituted, err := interpolation.Interpolate(document, interpolation.Options{LookupValue: lookup})
	if err != nil {
		return nil, fmt.Errorf("failed to substitute the variables: %w", err)
	}

	data, err := yaml.Marshal(substituted)
	if err != nil {
		return nil, fmt.Errorf("failed to write back: %w", err)
	}
	return data, nil
}

func writeOverrideTemplate(genPath *paths.Path, services []serviceInfo, appEnv types.Mapping, cgroupRules, groupNames []string) error {
	overrideTemplateFile := genPath.Join(app.OverrideTemplateFileName)

	// A leftover from a previous resolve would keep overriding services the app no longer has.
	if len(services) == 0 {
		slog.Debug("No services to override, skipping override compose template generation")
		if overrideTemplateFile.Exist() {
			if err := overrideTemplateFile.Remove(); err != nil {
				return fmt.Errorf("failed to remove existing override compose template: %w", err)
			}
		}
		return nil
	}

	data, err := yaml.Marshal(map[string]any{
		"services": servicesOverrides(services, appUserExpr, appEnv, cgroupRules, groupNames),
	})
	if err != nil {
		return err
	}
	return overrideTemplateFile.WriteFile(data)
}

// servicesOverrides is what to apply to the services the brick and service composes
// declare: they are not ours, so only these fields are stated.
func servicesOverrides(services []serviceInfo, user string, appEnv types.Mapping, cgroupRules, groupNames []string) map[string]any {
	type serviceOverride struct {
		User              *string           `yaml:"user,omitempty"`
		Volumes           []volume          `yaml:"volumes,omitempty"`
		GroupAdd          []string          `yaml:"group_add,omitempty"`
		DeviceCgroupRules []string          `yaml:"device_cgroup_rules,omitempty"`
		Labels            map[string]string `yaml:"labels,omitempty"`
		Environment       types.Mapping     `yaml:"environment,omitempty"`
	}

	overrides := make(map[string]any, len(services))
	for _, svc := range services {
		override := serviceOverride{
			GroupAdd: groupExprs(groupNames),
			Labels: map[string]string{
				DockerAppLabel:     "true",
				DockerAppPathLabel: appHomeRef,
			},
			Environment: templateEnvironment(appEnv),
		}
		// If service defines a user, do not override it
		if svc.user == nil {
			override.User = &user
		}
		if svc.requireDevices {
			override.DeviceCgroupRules = cgroupRules
			override.Volumes = []volume{{Type: "bind", Source: "/dev", Target: "/dev"}}
		}
		overrides[svc.name] = override
	}
	return overrides
}

// templateEnvironment is the `environment:` section of a template: the values the app
// is wired with, plus a reference to every host fact, resolved when it is rendered.
func templateEnvironment(appEnv types.Mapping) types.Mapping {
	env := appEnv.Clone()
	for name := range hostVariables {
		env[name] = "${" + name + "}"
	}
	// A brick can declare a VIDEO_DEVICE of its own, and it has to keep applying
	// when there is no camera to detect on the board.
	if brickValue, ok := appEnv["VIDEO_DEVICE"]; ok {
		env["VIDEO_DEVICE"] = fmt.Sprintf("${VIDEO_DEVICE:-%s}", brickValue)
	}
	return env
}

const thirdPartyBricksDir = "/opt/third-party-bricks"

const thirdPartyBricksVar = "THIRD_PARTY_BRICKS_PATH"
const thirdPartyBricksRef = "${" + thirdPartyBricksVar + "}"

// thirdPartyBrickMount binds the Python package of an installed third-party brick into the app
// container, in a folder of its own. The brick is imported by its name. The source is relative to
// the folder the bricks are installed in, which the render answers on the board the app runs on:
// a release does not ship the brick.
func thirdPartyBrickMount(brick *bricksindex.Brick, bricksDir *paths.Path) (volume, error) {
	source, err := thirdPartyBrickRef(brick.FullPath, bricksDir)
	if err != nil {
		return volume{}, fmt.Errorf("brick %s: %w", brick.ID, err)
	}
	target, err := thirdPartyBrickTarget(brick.ID)
	if err != nil {
		return volume{}, err
	}
	return volume{
		Type:   "bind",
		Source: source,
		Target: target,
		// The brick must have been installed: a missing folder is an error, not an empty brick.
		Bind: &bindOptions{CreateHostPath: false},
	}, nil
}

// thirdPartyBrickTarget is where the Python package of an installed brick is mounted in the app
// container: a folder of its own, named after a hash of the brick id.
func thirdPartyBrickTarget(id string) (string, error) {
	namespace, name, err := bricksindex.ParseBrickID(id)
	if err != nil {
		return "", fmt.Errorf("brick %s: %w", id, err)
	}
	hash := sha256.Sum256([]byte(namespace + "/" + name))
	return thirdPartyBricksDir + "/" + hex.EncodeToString(hash[:4]) + "/" + name, nil
}

// thirdPartyBrickRef is a path inside the folder the third-party bricks are installed in, as a
// reference to the host variable that answers it.
func thirdPartyBrickRef(p, bricksDir *paths.Path) (string, error) {
	rel, err := p.RelFrom(bricksDir)
	if inside, _ := p.IsInsideDir(bricksDir); err != nil || !inside {
		return "", fmt.Errorf("%s is not in the folder of the installed bricks %s", p, bricksDir)
	}
	return thirdPartyBricksRef + "/" + filepath.ToSlash(rel.String()), nil
}

// mountExpr binds a path where it is, `<host>:<container>` at another path in the
// container, `<...>:ro` read-only. It renders to nothing, and so is dropped, on a board
// that has not the path: never created, being optional.
func mountExpr(mount string) (string, error) {
	// Cut only the suffix: a led path is /sys/class/leds/blue:user.
	mount, readOnly := strings.CutSuffix(mount, ":ro")
	source, target := splitMount(mount)
	bind, err := json.Marshal(volume{
		Type:     "bind",
		Source:   source,
		Target:   target,
		ReadOnly: readOnly,
		Bind:     &bindOptions{CreateHostPath: false},
	})
	if err != nil {
		return "", err
	}
	return exprPrefix + fmt.Sprintf("{{ if pathExists %s }}%s{{ end }}", strconv.Quote(source), bind), nil
}

// splitMount reads the host and container paths of a mount: `<host>` is bound where it
// is, `<host>:<container>` at the container path given. Only an absolute right side is
// a container path, so a colon inside a path — a led is /sys/class/leds/blue:user — is
// left where it belongs.
func splitMount(mount string) (source, target string) {
	if i := strings.LastIndex(mount, ":"); i >= 0 && strings.HasPrefix(mount[i+1:], "/") {
		return mount[:i], mount[i+1:]
	}
	return mount, mount
}

func groupExprs(names []string) []string {
	exprs := make([]string, 0, len(names))
	for _, name := range names {
		exprs = append(exprs, exprPrefix+fmt.Sprintf("{{ groupID %s }}", strconv.Quote(name)))
	}
	return exprs
}

func cgroupRuleExprs(drivers []string) []string {
	exprs := make([]string, 0, len(drivers))
	for _, driver := range drivers {
		exprs = append(exprs, exprPrefix+fmt.Sprintf("{{ with deviceMajor %s }}c {{ . }}:* rmw{{ end }}", strconv.Quote(driver)))
	}
	return exprs
}
