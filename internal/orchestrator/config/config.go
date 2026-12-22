// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"cmp"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/arduino/go-paths-helper"
	semver "go.bug.st/relaxed-semver"

	"github.com/arduino/arduino-app-cli/internal/orchestrator/bricksindex"
	"github.com/arduino/arduino-app-cli/internal/platform"
)

// runnerVersion do not edit, this is generate with `task bump:runner-version`
var RunnerVersion = "0.14.1"

// defaultBricksIndexURL is the default URL for the Arduino Bricks index file.
const defaultBricksIndexURL = "https://downloads.arduino.cc/bricks/brick-index.tar.bz2"

type Configuration struct {
	appsDir                          *paths.Path
	dataDir                          *paths.Path
	releasesDir                      *paths.Path
	requiredRuntimes                 []RequiredRuntime
	customModelsDir                  *paths.Path
	modelsDir                        *paths.Path
	assetDir                         *paths.Path
	dockerRegistryBase               string
	usedPythonImageTag               string
	PythonImage                      string
	RunnerVersion                    string
	AllowRoot                        bool
	LibrariesAPIURL                  *url.URL
	EdgeImpulseAPIURL                *url.URL
	BricksIndex                      *bricksindex.IndexResource
	ArduinoPlatformVersionConstraint semver.Constraint
}

// RequiredRuntime is a host unit whose socket is bind-mounted into app
// containers, together with the supplementary group needed to access it.
type RequiredRuntime struct {
	Unit  string
	Group string
}

// New is the configuration of the app CRUD only: its directories, the catalog of the runner
// version in assets/<runnerVersion> as on a board, and the bricks index published by Arduino.
func New(appsDir, dataDir *paths.Path, runnerVersion string) Configuration {
	bricksIndexURL, _ := url.Parse(defaultBricksIndexURL) // a constant, always valid
	return Configuration{
		appsDir:       appsDir,
		dataDir:       dataDir,
		releasesDir:   dataDir.Join("releases"),
		assetDir:      dataDir.Join("assets", runnerVersion),
		RunnerVersion: runnerVersion,
		BricksIndex:   bricksindex.NewSignedIndexResource(bricksIndexURL),
	}
}

func NewFromEnv() (Configuration, error) {
	appsDir := paths.New(os.Getenv("ARDUINO_APP_CLI__APPS_DIR"))
	if appsDir == nil {
		home, err := os.UserHomeDir()
		if err != nil {
			return Configuration{}, err
		}
		appsDir = paths.New(home).Join("ArduinoApps")
	}

	if !appsDir.IsAbs() {
		wd, err := paths.Getwd()
		if err != nil {
			return Configuration{}, err
		}
		appsDir = wd.JoinPath(appsDir)
	}

	dataDir := paths.New(os.Getenv("ARDUINO_APP_CLI__DATA_DIR"))
	if dataDir == nil {
		dataDir = paths.New("/var/lib/arduino-app-cli")
	}

	// Where the releases are installed: not among the apps, they are not edited.
	releasesDir := paths.New(os.Getenv("ARDUINO_APP_CLI__RELEASES_DIR"))
	if releasesDir == nil {
		releasesDir = dataDir.Join("releases")
	}

	// Required host units bind-mounted as /run/<unit> into app containers.
	// Each entry is `<unit>[:<group>]`, where the optional group is the host
	// group required to access the unit socket.
	requiredRuntimesEnv, ok := os.LookupEnv("ARDUINO_APP_CLI__REQUIRED_RUNTIMES")
	if !ok {
		requiredRuntimesEnv = "arduino-router:arduino-router,arduino-cloud-connector"
	}
	var requiredRuntimes []RequiredRuntime
	for entry := range strings.SplitSeq(requiredRuntimesEnv, ",") {
		unit, group, _ := strings.Cut(entry, ":")
		if unit = strings.TrimSpace(unit); unit != "" {
			requiredRuntimes = append(requiredRuntimes, RequiredRuntime{
				Unit:  unit,
				Group: strings.TrimSpace(group),
			})
		}
	}

	// Directory where all AI models are installed.
	modelsDir := paths.New(os.Getenv("MODELS_PATH"))
	if modelsDir == nil {
		modelsDir = dataDir.Join("models")
	}

	// Ensure the custom modules directory exists
	customModelsDir := paths.New(os.Getenv("ARDUINO_APP_BRICKS__CUSTOM_MODEL_DIR"))
	if customModelsDir == nil {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			return Configuration{}, err
		}
		customModelsDir = paths.New(homeDir, ".arduino-bricks/models")
	}

	registryBase := getDockerRegistryBase()
	pythonImage, usedPythonImageTag := getPythonImageAndTag(registryBase)
	slog.Debug("Using pythonImage", slog.String("image", pythonImage))

	assetsDir := dataDir.Join("assets").Join(usedPythonImageTag)

	allowRoot, err := strconv.ParseBool(os.Getenv("ARDUINO_APP_CLI__ALLOW_ROOT"))
	if err != nil {
		allowRoot = false
	}

	librariesAPIURL := os.Getenv("LIBRARIES_API_URL")
	if librariesAPIURL == "" {
		librariesAPIURL = "https://api2.arduino.cc/libraries/v1/libraries"
	}
	parsedLibrariesURL, err := url.Parse(librariesAPIURL)
	if err != nil {
		return Configuration{}, fmt.Errorf("invalid LIBRARIES_API_URL: %w", err)
	}

	// The '-0' suffix keeps the pre-releases of 2.0.0 out: otherwise '2.0.0-rc.1' would be an accepted version.
	constraintStr := cmp.Or(os.Getenv("ARDUINO_APP_CLI__PLATFORM_VERSION_CONSTRAINT"), "<2.0.0-0")

	edgeImpulseAPIURL := os.Getenv("EDGE_IMPULSE_API_URL")
	if edgeImpulseAPIURL == "" {
		edgeImpulseAPIURL = "https://studio.edgeimpulse.com/v1"
	}

	parsedEdgeImpulseURL, err := url.Parse(edgeImpulseAPIURL)
	if err != nil {
		return Configuration{}, fmt.Errorf("invalid EDGE_IMPULSE_API_URL: %w", err)
	}

	// TODO: set the default URL of the bricks index once it is final.
	var bricksIndex *bricksindex.IndexResource
	{
		bricksIndexURL := cmp.Or(os.Getenv("ARDUINO_APP_CLI__BRICKS_INDEX_URL"), defaultBricksIndexURL)
		parsedBricksIndexURL, err := url.Parse(bricksIndexURL)
		if err != nil {
			return Configuration{}, fmt.Errorf("invalid ARDUINO_APP_CLI__BRICKS_INDEX_URL: %w", err)
		}
		// The index must be signed by Arduino, unless the check is disabled to use an index
		// that is not published by Arduino, e.g. during development.
		if skip, _ := strconv.ParseBool(os.Getenv("ARDUINO_APP_CLI__BRICKS_INDEX_SKIP_SIGNATURE_VERIFICATION")); skip {
			slog.Warn("The signature of the bricks index is not verified")
			bricksIndex = &bricksindex.IndexResource{URL: parsedBricksIndexURL}
		} else {
			bricksIndex = bricksindex.NewSignedIndexResource(parsedBricksIndexURL)
		}
	}

	constraint, err := semver.ParseConstraint(constraintStr)
	if err != nil {
		return Configuration{}, fmt.Errorf("invalid version constraint: %w", err)
	}
	slog.Debug("Using update version constraint", slog.String("constraint", constraintStr))

	c := Configuration{
		appsDir:                          appsDir,
		dataDir:                          dataDir,
		releasesDir:                      releasesDir,
		requiredRuntimes:                 requiredRuntimes,
		customModelsDir:                  customModelsDir,
		modelsDir:                        modelsDir,
		assetDir:                         assetsDir,
		dockerRegistryBase:               registryBase,
		PythonImage:                      pythonImage,
		usedPythonImageTag:               usedPythonImageTag,
		RunnerVersion:                    RunnerVersion,
		AllowRoot:                        allowRoot,
		LibrariesAPIURL:                  parsedLibrariesURL,
		EdgeImpulseAPIURL:                parsedEdgeImpulseURL,
		BricksIndex:                      bricksIndex,
		ArduinoPlatformVersionConstraint: constraint,
	}

	return c, nil
}

// EnsureFolders creates the folders required by arduino-app-cli.
//
// This must not be executed as root (e.g. under ALLOW_ROOT): the folders would
// be created root-owned and cause permission issues for the arduino user that
// runs the application. Callers should skip it when running as root.
func (c *Configuration) EnsureFolders() error {
	if err := c.AppsDir().MkdirAll(); err != nil {
		return err
	}
	if err := c.ModelsDir().MkdirAll(); err != nil {
		return err
	}
	if err := mkSharedDirAll(c.AssetDir()); err != nil {
		return err
	}
	if err := c.CustomModelsDir().MkdirAll(); err != nil {
		return err
	}
	if err := mkSharedDirAll(c.ReleasesDir()); err != nil {
		return err
	}

	return nil
}

func (c *Configuration) AppsDir() *paths.Path {
	return c.appsDir
}

func (c *Configuration) DataDir() *paths.Path {
	return c.dataDir
}

// RuntimeDir holds what the daemon shares with the app containers at run time: the control
// socket of each app, in a folder of its own. It is in the data dir, the same on every system.
func (c *Configuration) RuntimeDir() *paths.Path {
	return c.dataDir.Join("run")
}

// ReleasesDir holds the releases as they are installed, frozen: the app a release is
// run as is a copy of it, in the apps dir.
func (c *Configuration) ReleasesDir() *paths.Path {
	return c.releasesDir
}

// BricksIndexDir holds the bricks index, as downloaded from BricksIndex.
func (c *Configuration) BricksIndexDir() *paths.Path {
	return c.dataDir
}

// BricksDir holds the bricks installed from the bricks index, one folder per version.
func (c *Configuration) BricksDir() *paths.Path {
	return c.dataDir.Join("bricks")
}

func (c *Configuration) ExamplesBaseDir() *paths.Path {
	return c.dataDir.Join("examples")
}

func (c *Configuration) ExamplesAdditionalDirs() paths.PathList {
	return paths.PathList{
		c.ExamplesBaseDir().Join("core-and-foundational"),
		c.ExamplesBaseDir().Join("bricks")}
}

func (c *Configuration) ExamplesDirs(platform platform.Platform) paths.PathList {
	boardExampleDir := c.ExamplesBaseDir().Join("inspirational").Join(fmt.Sprintf("platform_%s", platform.BoardName))
	if boardExampleDir.Exist() {
		return paths.PathList{boardExampleDir, c.ExamplesBaseDir().Join("inspirational").Join("common")}
	}
	return paths.PathList{c.ExamplesBaseDir().Join("inspirational").Join("common")}
}

type RequiredRuntimeCandidate struct {
	Paths []string
	Group string
}

// RequiredRuntimeCandidates returns the socket paths every configured unit can have,
// with the group needed to access it. Which path the board has is decided at start.
func (c *Configuration) RequiredRuntimeCandidates() []RequiredRuntimeCandidate {
	candidates := make([]RequiredRuntimeCandidate, 0, len(c.requiredRuntimes))
	for _, runtime := range c.requiredRuntimes {
		candidates = append(candidates, RequiredRuntimeCandidate{
			Paths: []string{
				paths.New("/run", runtime.Unit).String(),
				paths.New("/var/run", runtime.Unit).String(),
				paths.New("/run", runtime.Unit+".sock").String(),
				paths.New("/var/run", runtime.Unit+".sock").String(),
			},
			Group: runtime.Group,
		})
	}
	return candidates
}

func (c *Configuration) AssetDir() *paths.Path {
	return c.assetDir
}

// MkTempAssetDir makes the dir the assets are provisioned in before it is renamed to
// AssetDir, so it already has the permissions AssetDir must have.
func (c *Configuration) MkTempAssetDir() (*paths.Path, error) {
	dir, err := c.assetDir.Parent().MkTempDir("dynamic-provisioning")
	if err != nil {
		return nil, err
	}
	if err := chmodSharedDir(dir); err != nil {
		_ = dir.RemoveAll()
		return nil, err
	}
	return dir, nil
}

// mkSharedDirAll creates the dir and makes it shared. A dir that already exists is left as
// it is: it may be owned by another user, who is the only one allowed to chmod it.
func mkSharedDirAll(dir *paths.Path) error {
	if dir.Exist() {
		return nil
	}
	if err := dir.MkdirAll(); err != nil {
		return err
	}
	return chmodSharedDir(dir)
}

// chmodSharedDir sets 0775 plus the setgid bit, so that what is created inside inherits
// the group. It is an explicit chmod because mkdir applies the umask and drops setgid.
func chmodSharedDir(dir *paths.Path) error {
	return os.Chmod(dir.String(), os.ModeSetgid|0o775)
}

// MkTempBuildDir is where a release is staged while it is built. Not the system temp
// dir: it holds the python environment of the app, and /tmp is in RAM on a board.
func (c *Configuration) MkTempBuildDir() (*paths.Path, error) {
	buildsDir := c.dataDir.Join("builds")
	if cacheDir, err := os.UserCacheDir(); err == nil {
		buildsDir = paths.New(cacheDir, "arduino-app-cli", "builds")
	} else {
		slog.Debug("no user cache dir, staging the release build in the data dir", slog.String("error", err.Error()))
	}

	if err := buildsDir.MkdirAll(); err != nil {
		return nil, err
	}
	return buildsDir.MkTempDir("release")
}

func (c *Configuration) CustomModelsDir() *paths.Path {
	return c.customModelsDir
}

// EIModelsDir is where a model deployed from the user's own Edge Impulse project is
// kept, one folder per model id.
func (c *Configuration) EIModelsDir() *paths.Path {
	return c.customModelsDir.Join("custom-ei")
}

func (c *Configuration) ModelsDir() *paths.Path {
	return c.modelsDir
}

func (c *Configuration) DockerRegistryBase() string {
	return c.dockerRegistryBase
}

func (c *Configuration) IsDevelopmentMode() bool {
	return c.RunnerVersion != c.usedPythonImageTag
}

func getDockerRegistryBase() string {
	registryBase := os.Getenv("DOCKER_REGISTRY_BASE")
	if registryBase == "" {
		registryBase = "ghcr.io/arduino/"
	}
	return registryBase
}

func getPythonImageAndTag(registryBase string) (string, string) {
	// Python image: image name (repository) and optionally a tag.
	pythonImageAndTag := os.Getenv("DOCKER_PYTHON_BASE_IMAGE")
	if pythonImageAndTag == "" {
		pythonImageAndTag = fmt.Sprintf("app-bricks/python-apps-base:%s", RunnerVersion)
	}
	pythonImage := path.Join(registryBase, pythonImageAndTag)
	var usedPythonImageTag string
	if idx := strings.LastIndex(pythonImage, ":"); idx != -1 {
		usedPythonImageTag = pythonImage[idx+1:]
	}
	return pythonImage, usedPythonImageTag
}
