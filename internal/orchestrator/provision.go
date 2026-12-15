// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/arduino/go-paths-helper"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/docker/cli/cli/command"

	"github.com/arduino/arduino-app-cli/internal/dockerhelper"
	"github.com/arduino/arduino-app-cli/internal/fatomic"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/app"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/config"
	"github.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

type volume struct {
	Type     string       `yaml:"type" json:"type"`
	Source   string       `yaml:"source" json:"source"`
	Target   string       `yaml:"target" json:"target"`
	ReadOnly bool         `yaml:"read_only,omitempty" json:"read_only,omitempty"`
	Bind     *bindOptions `yaml:"bind,omitempty" json:"bind,omitempty"`
}

type dependsOnCondition struct {
	Condition string `yaml:"condition"`
}

type logging struct {
	Driver  string            `yaml:"driver"`
	Options map[string]string `yaml:"options,omitempty"`
}

// A field holding an expression is a string here: what it renders to is a list.
type service struct {
	Image             string                        `yaml:"image"`
	DependsOn         map[string]dependsOnCondition `yaml:"depends_on,omitempty"`
	Volumes           []any                         `yaml:"volumes"`
	Ports             []string                      `yaml:"ports"`
	User              string                        `yaml:"user"`
	GroupAdd          []string                      `yaml:"group_add,omitempty"`
	DeviceCgroupRules []string                      `yaml:"device_cgroup_rules,omitempty"`
	SecurityOpt       []string                      `yaml:"security_opt,omitempty"`
	Entrypoint        string                        `yaml:"entrypoint"`
	Command           []string                      `yaml:"command,omitempty"`
	ExtraHosts        []string                      `yaml:"extra_hosts,omitempty"`
	Labels            map[string]string             `yaml:"labels,omitempty"`
	Environment       map[string]string             `yaml:"environment,omitempty"`
	Logging           *logging                      `yaml:"logging,omitempty"`
}

type Provision struct {
	docker      command.Cli
	pythonImage string
	appsDir     *paths.Path
}

func NewProvision(
	docker command.Cli,
	cfg config.Configuration,
) (*Provision, error) {
	provision := &Provision{
		docker:      docker,
		pythonImage: cfg.PythonImage,
		appsDir:     cfg.AppsDir(),
	}

	dynamicProvisionDir := cfg.AssetDir()

	// In development mode we want to make sure everything is fresh.
	if cfg.IsDevelopmentMode() {
		_ = dynamicProvisionDir.RemoveAll()
	}

	if dynamicProvisionDir.Exist() {
		return provision, nil
	}

	tmpProvisionDir, err := cfg.MkTempAssetDir()
	if err != nil {
		return nil, fmt.Errorf("failed to perform creation of dynamic provisioning dir: %w", err)
	}
	if err := provision.init(tmpProvisionDir.String()); err != nil {
		return nil, fmt.Errorf("failed to perform dynamic provisioning: %w", err)
	}
	fatomic.Sync()
	if err := tmpProvisionDir.Rename(dynamicProvisionDir); err != nil {
		return nil, fmt.Errorf("failed to rename tmp provisioning folder: %w", err)
	}
	fatomic.Sync()

	return provision, nil
}

// Resolve turns the app bricks and services into the compose templates it is started
// from, deriving them from the app and the target board and never from this host. The
// app runs under the app launcher, which can replace it in the same container.
func (p *Provision) Resolve(
	arduinoApp *app.ArduinoApp,
	genPath *paths.Path,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	cfg config.Configuration,
	appEnv types.Mapping,
	platform platform.Platform,
) error {
	return p.resolve(arduinoApp, genPath, bricksIndex, servicesIndex, cfg, appEnv, platform, true)
}

// ResolveRelease is Resolve for the templates a release freezes. Its app runs without the
// launcher: a release is never edited, so there is nothing to replace, and what it runs
// depends on no launcher version.
func (p *Provision) ResolveRelease(
	arduinoApp *app.ArduinoApp,
	genPath *paths.Path,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	cfg config.Configuration,
	appEnv types.Mapping,
	platform platform.Platform,
) error {
	return p.resolve(arduinoApp, genPath, bricksIndex, servicesIndex, cfg, appEnv, platform, false)
}

func (p *Provision) resolve(
	arduinoApp *app.ArduinoApp,
	genPath *paths.Path,
	bricksIndex *bricksindex.BricksIndex,
	servicesIndex *servicesindex.ServicesIndex,
	cfg config.Configuration,
	appEnv types.Mapping,
	platform platform.Platform,
	launcher bool,
) error {
	if arduinoApp == nil {
		return fmt.Errorf("provisioning failed: arduinoApp is nil")
	}

	// genPath is the .cache of the app, or the prebuild dir of a release.
	if genPath.NotExist() {
		if err := genPath.MkdirAll(); err != nil {
			return fmt.Errorf("provisioning failed: unable to create %s: %w", genPath, err)
		}
	}

	bricksIndex = bricksIndex.WithAppBricks(arduinoApp.LocalBricks)

	return generateComposeTemplate(arduinoApp, genPath, bricksIndex, servicesIndex, p.pythonImage, cfg, appEnv, platform, launcher)
}

// Render evaluates the templates against the board the app is being started on and
// writes the single compose file docker is given. appPath is where the app runs from,
// which is not where it is read from while a release is installed.
func (p *Provision) Render(
	ctx context.Context,
	arduinoApp *app.ArduinoApp,
	appPath *paths.Path,
	env types.Mapping,
	secrets types.Mapping,
) (*types.Project, error) {
	if arduinoApp == nil {
		return nil, fmt.Errorf("provisioning failed: arduinoApp is nil")
	}

	if arduinoApp.AppComposeTemplateFilePath().NotExist() {
		return nil, fmt.Errorf("provisioning failed: %s not found, the app was not resolved", app.MainTemplateFileName)
	}

	// The docker project names what docker creates, so it is the app installed here and
	// not the version of it: an upgrade must replace the containers of the one before.
	projectName := composeProjectName(appPath, p.appsDir)

	prj, err := renderComposeFile(ctx, arduinoApp, env, secrets, projectName)
	if err != nil {
		return nil, fmt.Errorf("provisioning failed to render the app compose file: %w", err)
	}

	provisionComposeVolumes(prj)
	return prj, nil
}

func (p *Provision) init(srcPath string) error {
	return dockerhelper.Run(context.Background(), p.docker.Client(), dockerhelper.RunOptions{
		Image: p.pythonImage,
		Entrypoint: []string{"/bin/bash", "-c", fmt.Sprintf("%s && %s",
			"arduino-bricks-list-modules -o /app/bricks-list.yaml -m /app/models-list.yaml",
			"arduino-bricks-list-modules --provision-compose -o /app",
		)},
		Binds: []string{srcPath + ":/app"},
	})
}

const (
	DockerAppLabel     = "cc.arduino.app"
	DockerAppMainLabel = "cc.arduino.app.main"
	DockerAppPathLabel = "cc.arduino.app.path"
	// DockerAppLauncherLabel marks a main container whose app is run by the app launcher.
	DockerAppLauncherLabel = "cc.arduino.app.launcher"
)

const dockerApparmorProfile = "arduino-docker-profile"

const apparmorProfilesDir = "/etc/apparmor.d"

// apparmorSecurityOpt returns the security_opt selecting our AppArmor profile, or nil
// when the profile is not installed (e.g. the package is not installed, or AppArmor is
// unavailable on the host) so that docker falls back to its default behavior.
func apparmorSecurityOpt() []string {
	if _, err := os.Stat(filepath.Join(apparmorProfilesDir, dockerApparmorProfile)); err != nil {
		return nil
	}
	return []string{"apparmor=" + dockerApparmorProfile}
}

type serviceInfo struct {
	name           string
	hasHealthcheck bool
	user           *string
	requireDevices bool
	build          bool
}

// extractServicesFromComposeFile reads what a brick or service compose declares: its
// services, their healthcheck and their user. No variable takes part, none is resolved.
func extractServicesFromComposeFile(composeFile *paths.Path) ([]serviceInfo, error) {
	content, err := composeFile.ReadFile()
	if err != nil {
		return nil, err
	}

	prj, err := loader.LoadWithContext(
		context.Background(),
		types.ConfigDetails{
			ConfigFiles: []types.ConfigFile{{Filename: composeFile.String(), Content: content}},
			WorkingDir:  composeFile.Parent().String(),
			Environment: types.Mapping{},
		},
		func(o *loader.Options) { o.SetProjectName("default", false); o.SkipConsistencyCheck = true },
		loader.WithSkipValidation,
	)
	if err != nil {
		return nil, err
	}

	services := make([]serviceInfo, 0, len(prj.Services))
	for name, svc := range prj.Services {
		hasHealthcheck := svc.HealthCheck != nil && len(svc.HealthCheck.Test) > 0
		var userPtr *string
		if svc.User != "" {
			userPtr = new(svc.User)
		}
		services = append(services, serviceInfo{
			name:           name,
			hasHealthcheck: hasHealthcheck,
			user:           userPtr,
			build:          svc.Build != nil,
		})
	}
	return services, nil
}

func provisionComposeVolumes(prj *types.Project) {
	for name, svc := range prj.Services {
		if name == "main" {
			continue
		}
		for _, v := range svc.Volumes {
			if v.Type != types.VolumeTypeBind {
				continue
			}
			hostDirectory := paths.New(v.Source)
			if !hostDirectory.Exist() {
				if err := hostDirectory.MkdirAll(); err != nil {
					slog.Warn("Failed to create host directory for compose file", slog.String("service", name), slog.String("host_directory", hostDirectory.String()), slog.Any("error", err))
				} else {
					slog.Debug("Pre-provisioning host directory for compose file", slog.String("service", name), slog.String("host_directory", hostDirectory.String()))
					if err := shareWithGroup(hostDirectory, appGroupName); err != nil {
						slog.Warn("Failed to share host directory with the app group", slog.String("service", name), slog.String("host_directory", hostDirectory.String()), slog.Any("error", err))
					}
				}
			}
		}
	}
}

// appGroupName is the group the containers of the services run in: the one that has to
// be able to write what the cli creates for them.
const appGroupName = "arduino"

// shareWithGroup lets the group write the directory, and what is created in it: the
// cli creates it as its own user, while a service may run as another uid in the group.
// The group is set before the mode: setgid is dropped when the owner is not in it.
func shareWithGroup(dir *paths.Path, groupName string) error {
	group, err := user.LookupGroup(groupName)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return err
	}
	if err := os.Chown(dir.String(), -1, gid); err != nil {
		return err
	}
	// MkdirAll is subject to the umask, so the mode is set explicitly.
	return os.Chmod(dir.String(), 0775|os.ModeSetgid)
}
