// This file is part of arduino-app-cli.
//
// SPDX-FileCopyrightText: Arduino s.r.l. and/or its affiliated companies
// SPDX-License-Identifier: GPL-3.0-or-later

package updatetest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func fetchDebPackageLatest(t *testing.T, path, repo string) string {
	t.Helper()

	repo = fmt.Sprintf("github.com/%s", repo)
	cmd := exec.Command(
		"gh", "release", "list",
		"--repo", repo,
		"--exclude-pre-releases",
		"--limit", "1",
	)

	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("command failed: %v\nOutput: %s", err, output)
	}

	fields := strings.Fields(string(output))
	if len(fields) == 0 {
		t.Fatal("could not parse tag from gh release list output")
	}
	tag := fields[0]

	t.Logf("Repo: %s Detected tag: %s", repo, tag)
	cmd2 := exec.Command(
		"gh", "release", "download",
		tag,
		"--repo", repo,
		"--pattern", "*.deb",
		"--dir", path,
		// An interrupted run leaves its debs behind, and gh fails on an existing file.
		"--clobber",
	)

	out, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("download failed: %v\nOutput: %s", err, out)
	}

	return tag

}

func buildDebVersion(t *testing.T, storePath, tagVersion, arch string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	outputDir := filepath.Join(cwd, storePath)

	tagVersion = fmt.Sprintf("VERSION=%s", tagVersion)
	arch = fmt.Sprintf("ARCH=%s", arch)
	outputDir = fmt.Sprintf("OUTPUT=%s", outputDir)

	cmd := exec.Command(
		"go", "tool", "task", "build-deb",
		tagVersion,
		arch,
		outputDir,
	)

	// Without the output a failing task only reports task's own exit code 201.
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("failed to run build command: %v\n%s", err, out)
	}
}

func genMajorTag(t *testing.T, tag string) string {
	t.Helper()

	parts := strings.Split(tag, ".")
	last := parts[len(parts)-1]

	lastNum, _ := strconv.Atoi(strings.TrimPrefix(last, "v"))
	lastNum++

	parts[len(parts)-1] = strconv.Itoa(lastNum)
	newTag := strings.Join(parts, ".")

	return newTag
}

func genMinorTag(t *testing.T, tag string) string {
	t.Helper()

	buildVersion := func(major, minor, patch string) string {
		newTag := strings.Join([]string{major, minor, patch}, ".")
		if !strings.HasPrefix(newTag, "v") {
			newTag = "v" + newTag
		}
		return newTag
	}

	parts := strings.Split(tag, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid tag format: %s", tag)
	}
	majorPart := parts[0]
	minorPart := parts[1]
	patchPart := parts[2]

	if patchNum, _ := strconv.Atoi(patchPart); patchNum > 0 {
		patchNum--
		return buildVersion(majorPart, minorPart, strconv.Itoa(patchNum))
	}
	if minorNum, _ := strconv.Atoi(minorPart); minorNum > 0 {
		minorNum--
		return buildVersion(majorPart, strconv.Itoa(minorNum), "0")
	}
	if majorNum, _ := strconv.Atoi(strings.TrimPrefix(majorPart, "v")); majorNum > 0 {
		majorNum--
		return buildVersion(strconv.Itoa(majorNum), "9", "0")
	}
	return buildVersion(parts[0], parts[1], parts[2])
}

func buildDockerImage(t *testing.T, dockerfile, name, arch string, buildArgs ...string) { // nolint:unparam
	t.Helper()

	args := []string{"build", "--build-arg", fmt.Sprintf("ARCH=%s", arch)}
	for _, arg := range buildArgs {
		args = append(args, "--build-arg", arg)
	}
	// The distribution under test, the dockerfile default applies when it is unset.
	if image := os.Getenv("TEST_BASE_IMAGE"); image != "" {
		args = append(args, "--build-arg", "BASE_IMAGE="+image)
	}
	// Set to 0 to run the real `system init` instead of the shim that skips it.
	if skip := os.Getenv("TEST_SKIP_SYSTEM_INIT"); skip != "" {
		args = append(args, "--build-arg", "SKIP_SYSTEM_INIT="+skip)
	}
	args = append(args, "-t", name, "-f", dockerfile, ".")

	cmd := exec.Command("docker", args...) //nolint:gosec

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Docker build failed: %v\n%s", err, out)
	}

	t.Log("Docker build succeeded!")
}

func startDockerContainer(t *testing.T, containerName string, containerImageName string) {
	t.Helper()

	args := []string{
		"run", "--rm", "-d",
		"--privileged",
		"-v", "/var/run/docker.sock:/var/run/docker.sock",
		"-e", "DOCKER_HOST=unix:///var/run/docker.sock",
		"--name", containerName,
	}
	if runtime.GOOS == "linux" {
		args = append(args,
			"--cgroupns=host",
			"--network", "host",
			"-v", "/sys/fs/cgroup:/sys/fs/cgroup:rw",
		)
	} else {
		// A docker VM on macOS, colima or Docker Desktop: its cgroup tree is not
		// ours to share, and host networking there does not reach the daemon port.
		// Sharing the cgroup namespace kills the docker daemon of the VM.
		args = append(args, "-p", "8800:8800")
	}
	args = append(args, containerImageName)

	cmd := exec.Command("docker", args...) //nolint:gosec

	if err := cmd.Run(); err != nil {
		t.Fatalf("failed to run container: %v", err)
	}

}

// dockerExec runs a command in the container. The timeout matters: a wedged
// docker daemon must not hold the test, or its cleanup, for ever.
func dockerExec(t *testing.T, containerName string, command ...string) ([]byte, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	args := append([]string{"exec", containerName}, command...)
	return exec.CommandContext(ctx, "docker", args...).CombinedOutput() //nolint:gosec
}

// dockerExecDetached starts a command in the container and returns without
// waiting for it. The command keeps running until the container is removed.
func dockerExecDetached(t *testing.T, containerName string, command ...string) {
	t.Helper()

	args := append([]string{"exec", "-d", containerName}, command...)
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil { //nolint:gosec
		t.Fatalf("failed to run detached command: %v\n%s", err, out)
	}
}

// getAppCliVersion reports the running daemon's version, not the binary on disk.
func getAppCliVersion(t *testing.T, containerName string) string {
	t.Helper()

	var version struct {
		Version       string `json:"version"`
		DaemonVersion string `json:"daemon_version"`
	}
	// The old daemon keeps serving until its restart completes.
	deadline := time.Now().Add(90 * time.Second)
	for {
		cmd := exec.Command(
			"docker", "exec",
			"--user", "1000",
			containerName,
			"arduino-app-cli", "version", "--format", "json",
		)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("command failed: %v\nOutput: %s", err, output)
		}
		require.NoError(t, json.Unmarshal(output, &version))

		if version.Version != "" && version.Version == version.DaemonVersion {
			return version.DaemonVersion
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon reports version %q while the installed binary is %q",
				version.DaemonVersion, version.Version)
		}
		time.Sleep(time.Second)
	}
}

// getPackageVersion reports the installed version of a deb, or "" when the
// package is not installed.
func getPackageVersion(t *testing.T, containerName, pkg string) string { // nolint:unparam
	t.Helper()

	output, err := dockerExec(t, containerName, "dpkg-query", "-W", "-f=${Status} ${Version}", pkg)
	if err != nil {
		t.Logf("dpkg-query for %s failed: %v\n%s", pkg, err, output)
		return ""
	}

	fields := strings.Fields(string(output))
	if len(fields) != 4 || strings.Join(fields[:3], " ") != "install ok installed" {
		return ""
	}
	return fields[3]
}

func runSystemUpdate(t *testing.T, containerName string) {
	t.Helper()

	cmd := exec.Command(
		"docker", "exec",
		"--user", "1000",
		containerName,
		"arduino-app-cli", "--log-level", "debug", "system", "update", "--only-arduino", "--yes",
	)

	// The output is streamed and kept: the copy is read for a sudo denial.
	var out bytes.Buffer
	cmd.Stderr = io.MultiWriter(os.Stderr, &out)
	cmd.Stdout = io.MultiWriter(os.Stdout, &out)
	err := cmd.Run()
	requireNoSudoDenial(t, "system update", out.Bytes())
	if err != nil {
		// The apt service SIGTERMs the current process after upgrading the
		// arduino-app-cli package itself, so exit status 143 (128 + SIGTERM)
		// is an expected successful outcome for the CLI path.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 143 {
			t.Logf("system update exited with SIGTERM (143), treating as success")
			return
		}
		require.NoError(t, err, "system update failed")
	}
}

const daemonHost = "127.0.0.1:8800"

// startDaemonContainer starts the container and waits for the daemon, making sure the
// daemon's own log always ends up in the test output.
func startDaemonContainer(t *testing.T, containerName, imageName string) {
	t.Helper()

	t.Logf("start container %s and wait for daemon", containerName)
	startDockerContainer(t, containerName, imageName)
	t.Cleanup(func() { stopDockerContainer(t, containerName) })
	// Registered after the stop so LIFO reads the journal while the container lives.
	t.Cleanup(func() { dumpDaemonJournal(t, containerName) })

	waitForDaemonUnit(t, containerName, 60*time.Second)
	waitForPort(t, daemonHost, 30*time.Second)
}

// waitForDaemonUnit waits for the service inside the container, so a daemon that
// never starts is not reported as a port that never opens.
func waitForDaemonUnit(t *testing.T, containerName string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		output, _ := dockerExec(t, containerName, "systemctl", "is-active", "arduino-app-cli.service")
		state := strings.TrimSpace(string(output))
		if state == "active" {
			t.Logf("the daemon unit is active in %s", containerName)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the daemon unit of %s is %q after %v", containerName, state, timeout)
		}
		time.Sleep(time.Second)
	}
}

// dumpDaemonJournal prints the daemon's own log, which the SSE stream does not carry.
func dumpDaemonJournal(t *testing.T, containerName string) {
	t.Helper()

	// No tail limit: the daemon restarts right after the moment of interest, so
	// the entries we need are not at the end.
	output, err := dockerExec(t, containerName,
		"journalctl", "-u", "arduino-app-cli.service", "--no-pager", "-o", "short-precise")
	if err != nil {
		t.Logf("could not read the daemon journal: %v\n%s", err, output)
		return
	}
	t.Logf("daemon journal of %s:\n%s", containerName, output)
	requireNoSudoDenial(t, "the daemon journal", output)
}

// requireSudoRules fails when the installed sudoers file does not allow a command
// of the cli. It runs as the daemon user, whose rules are the ones that matter.
func requireSudoRules(t *testing.T, containerName string) {
	t.Helper()

	cmd := exec.Command("docker", "exec", "--user", "1000", containerName, "arduino-app-cli", "system", "check")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "system check failed:\n%s", output)
	t.Logf("system check of %s:\n%s", containerName, output)
}

// requireNoSudoDenial fails on a command sudo refused, which the daemon swallows.
func requireNoSudoDenial(t *testing.T, source string, out []byte) {
	t.Helper()

	for _, marker := range []string{"a password is required", "is not allowed to execute", "no tty present"} {
		if strings.Contains(string(out), marker) {
			t.Errorf("sudo refused a command in %s (%q): a rule of the sudoers file is missing", source, marker)
		}
	}
}

func removeDockerImage(t *testing.T, imageName string) {
	t.Helper()

	cmd := exec.Command("docker", "rmi", "-f", imageName)
	t.Log("Removing Docker image " + imageName)
	if err := cmd.Run(); err != nil {
		t.Logf("Warning: could not remove image: %v\n", err)
	}
}

func stopDockerContainer(t *testing.T, containerName string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cleanupCmd := exec.CommandContext(ctx, "docker", "rm", "-f", containerName)

	t.Log("Removing Docker container " + containerName)
	if err := cleanupCmd.Run(); err != nil {
		t.Logf("Warning: could not remove container: %v\n", err)
	}
}

func putUpdateRequest(t *testing.T, host string) {

	t.Helper()

	url := fmt.Sprintf("http://%s/v1/system/update/apply", host)

	req, err := http.NewRequest(http.MethodPut, url, nil)
	if err != nil {
		t.Fatalf("Error creating request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Error sending request: %v", err)
	}
	defer resp.Body.Close()

	require.Equal(t, 202, resp.StatusCode)

}

// updateApplyError mirrors the daemon's error body for a failed apply request.
type updateApplyError struct {
	Code    string `json:"code"`
	Details string `json:"details"`
}

// applyUpdateExpectingError calls the apply endpoint and returns the decoded
// error. A failure here is synchronous: it comes from listing the upgradable
// packages, before the asynchronous upgrade starts.
func applyUpdateExpectingError(t *testing.T, host string) updateApplyError {
	t.Helper()

	url := fmt.Sprintf("http://%s/v1/system/update/apply", host)
	req, err := http.NewRequest(http.MethodPut, url, nil)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var applyErr updateApplyError
	require.NoError(t, json.Unmarshal(body, &applyErr))
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode,
		"expected a failure before the upgrade starts, got %d: %s", resp.StatusCode, body)
	require.NotEmpty(t, applyErr.Code, "the error body carries no code: %s", body)
	return applyErr
}

// holdAptLock keeps the apt locks for the whole test, so apt-get fails with
// "Could not get lock" instead of waiting. apt takes fcntl locks, which flock(1)
// does not conflict with, hence the python holder.
func holdAptLock(t *testing.T, containerName string) {
	t.Helper()

	const holder = `
import fcntl, time
held = []
for path in ("/var/lib/apt/lists/lock", "/var/lib/dpkg/lock-frontend"):
    f = open(path, "w")
    fcntl.lockf(f, fcntl.LOCK_EX | fcntl.LOCK_NB)
    held.append(f)
open("/tmp/apt-lock-held", "w").close()
time.sleep(300)
`

	// Detached: the exec returns while python keeps the locks.
	dockerExecDetached(t, containerName, "python3", "-c", holder)

	// Wait until the locks are taken, so apt cannot slip in first.
	require.Eventually(t, func() bool {
		_, err := dockerExec(t, containerName, "test", "-f", "/tmp/apt-lock-held")
		return err == nil
	}, 10*time.Second, 100*time.Millisecond, "the apt lock was never acquired")
}

// blockInternet makes the daemon's connectivity probe fail. /etc/resolv.conf and
// /etc/hosts are per container, so this does not touch the host even when the
// container shares its network. Both are needed: glibc merges /etc/hosts with
// DNS, so pinning the host alone still resolves through the real DNS.
func blockInternet(t *testing.T, containerName string) {
	t.Helper()

	// 192.0.2.1 is TEST-NET-1, never routed.
	out, err := dockerExec(t, containerName, "sh", "-c",
		"printf 'nameserver 192.0.2.1\\n' > /etc/resolv.conf && "+
			"echo '192.0.2.1 downloads.arduino.cc' >> /etc/hosts")
	require.NoError(t, err, "failed to block the network:\n%s", out)
}

func NewSSEClient(ctx context.Context, url string) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			_ = yield(Event{}, err)
			return
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			_ = yield(Event{}, err)
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != 200 {
			_ = yield(Event{}, fmt.Errorf("got response status code %d", resp.StatusCode))
			return
		}

		reader := bufio.NewReader(resp.Body)

		evt := Event{}
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				_ = yield(Event{}, err)
				return
			}
			switch {
			case strings.HasPrefix(line, "data:"):
				evt.Data = []byte(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			case strings.HasPrefix(line, "event:"):
				evt.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "id:"):
				evt.ID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			case strings.HasPrefix(line, "\n"):
				if !yield(evt, nil) {
					return
				}
				evt = Event{}
			default:
				_ = yield(Event{}, fmt.Errorf("unknown line: '%s'", line))
				return
			}
		}
	}
}

type Event struct {
	ID    string
	Event string
	Data  []byte // json
}

func waitForPort(t *testing.T, host string, timeout time.Duration) { // nolint:unparam
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", host, 500*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			t.Logf("Server is up on %s", host)
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("Server at %s did not start within %v", host, timeout)
}

func waitForRestart(t *testing.T, host string) {
	t.Helper()

	url := fmt.Sprintf("http://%s/v1/system/update/events", host)

	itr := NewSSEClient(t.Context(), url)
	for event, err := range itr {
		require.NoError(t, err)
		t.Logf("Received event: ID=%s, Event=%s, Data=%s\n", event.ID, event.Event, string(event.Data))
		if event.Event == "restarting" {
			break
		}
		require.NotEqual(t, "done", event.Event, "the update ended without a restart")
	}
}

func waitForDone(t *testing.T, host string) {
	t.Helper()

	url := fmt.Sprintf("http://%s/v1/system/update/events", host)

	itr := NewSSEClient(t.Context(), url)
	for event, err := range itr {
		require.NoError(t, err)
		t.Logf("Received event: ID=%s, Event=%s, Data=%s\n", event.ID, event.Event, string(event.Data))
		if event.Event == "done" {
			break
		}
	}
}
