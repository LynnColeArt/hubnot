//go:build unix

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A worker that stops `hn runner once` must not leave the gate running: the
// gate's process group, including a child the step started, ends with hn.
func TestRunnerOnceStopSignalEndsTheRunningGate(t *testing.T) {
	cli, worker, requester, _ := newGateRunner(t, "#!/bin/sh\n/bin/sleep 300\nprintf 'slow gate finished\\n'\n")
	command := exec.Command(cli.binary, "runner", "once", "--accept-pipeline", "proof",
		"--accept-actor", requester, "--backend", "host", "--allow-unsafe-host-execution")
	command.Dir, command.Env = worker, cli.env
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	command.Stdout = writer
	command.Stderr = writer
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	var gate []int
	t.Cleanup(func() {
		_ = command.Process.Kill()
		for _, pid := range gate {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	var mu sync.Mutex
	var output bytes.Buffer
	accepted := make(chan struct{})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		scanner := bufio.NewScanner(reader)
		signalled := false
		for scanner.Scan() {
			mu.Lock()
			output.WriteString(scanner.Text() + "\n")
			mu.Unlock()
			if !signalled && strings.Contains(scanner.Text(), "Runner accepted request") {
				signalled = true
				close(accepted)
			}
		}
	}()
	select {
	case <-accepted:
	case <-time.After(60 * time.Second):
		t.Fatal("runner never accepted the request")
	}

	deadline := time.Now().Add(20 * time.Second)
	for len(gate) < 2 && time.Now().Before(deadline) {
		gate = descendantPIDs(t, command.Process.Pid)
		time.Sleep(50 * time.Millisecond)
	}
	if len(gate) < 2 {
		t.Fatalf("expected the gate shell and its sleep child under hn, found %v", gate)
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- command.Wait() }()
	select {
	case err = <-waited:
	case <-time.After(30 * time.Second):
		t.Fatal("hn runner once did not exit after SIGTERM")
	}
	for _, pid := range gate {
		alive := true
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if !processAlive(pid) {
				alive = false
				break
			}
		}
		if alive {
			t.Fatalf("gate process %d outlived hn runner once", pid)
		}
	}
	<-readDone
	mu.Lock()
	text := output.String()
	mu.Unlock()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("runner once after SIGTERM: %v\n%s", err, text)
	}
	if !strings.Contains(text, "runner stopped by signal; no result was recorded") {
		t.Fatalf("runner once did not report the stop:\n%s", text)
	}
	if strings.Contains(text, "Runner recorded") {
		t.Fatalf("a stopped runner recorded a result:\n%s", text)
	}
}

// A stop that arrives while a finished result is being published must not claim
// that no result was recorded: the result is already signed in the local clone.
func TestRunnerOnceStopSignalDuringPublicationKeepsTheResult(t *testing.T) {
	signals := t.TempDir()
	ran, publishing, release := filepath.Join(signals, "ran"), filepath.Join(signals, "publishing"), filepath.Join(signals, "release")
	cli, worker, requester, remote := newGateRunner(t, "#!/bin/sh\n: > '"+ran+"'\n")
	// Only the push after the gate ran is held, then refused.
	hook := "#!/bin/sh\n[ -e '" + ran + "' ] || exit 0\n: > '" + publishing + "'\n" +
		"n=0\nwhile [ ! -e '" + release + "' ] && [ $n -lt 300 ]; do /bin/sleep 0.1; n=$((n+1)); done\nexit 1\n"
	betaContributionWrite(t, filepath.Join(remote, "hooks/pre-receive"), []byte(hook), 0o700)
	command := exec.Command(cli.binary, "runner", "once", "--accept-pipeline", "proof",
		"--accept-actor", requester, "--backend", "host", "--allow-unsafe-host-execution")
	command.Dir, command.Env = worker, cli.env
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- command.Wait() }()
	t.Cleanup(func() { _ = command.Process.Kill() })
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(publishing); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("runner never started publishing its result")
		}
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	select {
	case err = <-waited:
	case <-time.After(60 * time.Second):
		t.Fatal("hn runner once did not exit after the publication was refused")
	}
	text := output.String()
	if err == nil {
		t.Fatalf("runner once hid the failed publication:\n%s", text)
	}
	if !strings.Contains(text, "Runner recorded passed result") {
		t.Fatalf("the gate result was not recorded:\n%s", text)
	}
	if strings.Contains(text, "no result was recorded") {
		t.Fatalf("runner once denied a result it had recorded:\n%s", text)
	}
}

// newGateRunner returns a runner clone holding one pending request whose only
// pipeline step is the given script, the requester's actor and the bare remote.
func newGateRunner(t *testing.T, action string) (*betaContributionCLI, string, string, string) {
	t.Helper()
	cli := newBetaContributionCLI(t, runnerAcceptanceBinary(t, true))
	owner := cli.repository()
	cli.hn(owner, true, "init", "--name", "Requester")
	requester := cli.actor(owner)
	policy, err := json.Marshal(map[string]any{
		"version": "hn.policy/0", "maintainers": []string{requester},
		"proposals": map[string]any{"requiredAccepts": 1}, "pipelines": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	betaContributionWrite(t, filepath.Join(owner, ".hn/policy.json"), policy, 0o644)
	raw, err := json.Marshal(map[string]any{"version": "hn.pipeline/0", "steps": []any{map[string]any{
		"name": "gate", "command": "./.hn/actions/gate", "timeoutSeconds": 600,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	betaContributionWrite(t, filepath.Join(owner, ".hn/pipelines/proof.json"), raw, 0o644)
	betaContributionWrite(t, filepath.Join(owner, ".hn/actions/gate"), []byte(action), 0o755)
	cli.commit(owner, "Gate pipeline")
	base := cli.git(owner, "rev-parse", "HEAD")
	remote := filepath.Join(t.TempDir(), "project.git")
	cli.git(owner, "clone", "--quiet", "--bare", owner, remote)
	cli.git(owner, "remote", "add", "origin", remote)
	cli.commit(owner, "Candidate")
	cli.hn(owner, true, "proposal", "open", "--base", base, "--head", "HEAD", "Gate candidate")
	proposal, _ := runnerAcceptanceHead(t, cli, owner, requester)
	cli.hn(owner, true, "run", "request", proposal, "proof")
	cli.hn(owner, true, "sync", "origin")
	worker := filepath.Join(t.TempDir(), "runner")
	cli.git(owner, "clone", "--quiet", remote, worker)
	cli.hn(worker, true, "init", "--name", "Runner")
	return cli, worker, requester, remote
}

// descendantPIDs lists every process below root, from ps so it works on
// Linux and macOS alike.
func descendantPIDs(t *testing.T, root int) []int {
	t.Helper()
	listing, err := exec.Command("ps", "-A", "-o", "pid=", "-o", "ppid=").Output()
	if err != nil {
		t.Fatal(err)
	}
	children := map[int][]int{}
	for _, line := range strings.Split(string(listing), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 == nil && err2 == nil {
			children[ppid] = append(children[ppid], pid)
		}
	}
	var found []int
	queue := append([]int(nil), children[root]...)
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		found = append(found, pid)
		queue = append(queue, children[pid]...)
	}
	return found
}

func processAlive(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	// A zombie still answers kill 0; ps reports its state as Z.
	state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	return !strings.HasPrefix(strings.TrimSpace(string(state)), "Z")
}
