// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

// In wasm the test cannot run go: it checks the wasm graph from the other platforms.
//go:build !js

package appbook

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// forbiddenDeps are the packages that run the apps on a board: appbook runs without docker, in
// App Lab and in the browser. Libraries that only read data, such as compose-go and go-units, are
// allowed.
var forbiddenDeps = regexp.MustCompile(`^(` + strings.Join([]string{
	`github\.com/docker/cli/`,
	`github\.com/docker/docker/`,
	`github\.com/docker/compose/`,
	`github\.com/moby/`,
	`github\.com/arduino/arduino-app-cli/internal/dockerhelper`,
	`github\.com/arduino/arduino-app-cli/internal/orchestrator$`,
	`github\.com/arduino/arduino-app-cli/internal/orchestrator/modelsindex`,
	`github\.com/arduino/arduino-app-cli/internal/orchestrator/servicesindex`,
}, "|") + `)`)

// TestNoDockerDependencies checks the whole import graph of appbook on every platform: a package
// that appbook imports cannot bring docker in either.
func TestNoDockerDependencies(t *testing.T) {
	for _, target := range []struct{ goos, goarch string }{{"", ""}, {"js", "wasm"}, {"windows", "amd64"}} {
		name := target.goos
		if name == "" {
			name = "native"
		}
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("go", "list", "-deps", ".")
			cmd.Env = os.Environ()
			if target.goos != "" {
				cmd.Env = append(cmd.Env, "GOOS="+target.goos, "GOARCH="+target.goarch)
			}
			out, err := cmd.Output()
			require.NoError(t, err)
			var forbidden []string
			for dep := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
				if forbiddenDeps.MatchString(dep) {
					forbidden = append(forbidden, dep)
				}
			}
			require.Empty(t, forbidden, "appbook depends on packages that need docker")
		})
	}
}
