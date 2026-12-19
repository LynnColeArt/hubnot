package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hubnot/internal/hostfs"
)

// runLockProbeStep records in the marker whether another process holds lock
// while the step runs ("held" or "free"), then "executed" as the fixture expects.
// The probe runs in perl because flock(1) is not installed everywhere hn tests.
func runLockProbeStep(lock string) func(marker string) PipelineStep {
	return func(marker string) PipelineStep {
		return PipelineStep{Name: "Observe run lock", Command: "sh", Args: []string{"-c",
			`if perl -MFcntl=:flock -e 'open(my $f, ">>", $ARGV[0]) or exit 2; exit(flock($f, LOCK_EX|LOCK_NB) ? 0 : 1)' "$2"; then printf 'free\n' >> "$1"; else printf 'held\n' >> "$1"; fi; printf 'executed\n' >> "$1"`,
			"hn-test", marker, lock}}
	}
}

func holdLockFile(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	if err := hostfs.Flock(int(file.Fd()), hostfs.LOCK_EX|hostfs.LOCK_NB); err != nil {
		t.Fatalf("could not hold %s for the test: %v", path, err)
	}
	return file
}

// lockFileIsFree probes the exclusive lock without keeping it.
func lockFileIsFree(t *testing.T, path string) bool {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if err := hostfs.Flock(int(file.Fd()), hostfs.LOCK_EX|hostfs.LOCK_NB); err != nil {
		return false
	}
	_ = hostfs.Flock(int(file.Fd()), hostfs.LOCK_UN)
	return true
}

func markerLines(t *testing.T, marker string) []string {
	t.Helper()
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(raw))
}

// TestRunnerOnceRunLockHeldWhileTheRequestRuns pins --run-lock: the step sees
// the lock held by the runner, and the lock is free once the run is recorded.
func TestRunnerOnceRunLockHeldWhileTheRequestRuns(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "runners.lock")
	f := newEfficiencyFixtureWithStep(t, false, runLockProbeStep(lock))
	f.request(f.author, f.proposal, "test", "")
	options := f.options()
	options.RunLock = lock

	f.execute(options)
	if lines := markerLines(t, f.marker); len(lines) < 2 || lines[0] != "held" {
		t.Fatalf("the pipeline step saw %v, want the run lock held", lines)
	}
	if !lockFileIsFree(t, lock) {
		t.Fatal("the run lock was still held after the run was recorded")
	}
}

// TestRunnerOnceRunLockNotTakenWithoutAnAcceptedRequest: with nothing to run,
// the runner returns without waiting for a lock that another process holds.
func TestRunnerOnceRunLockNotTakenWithoutAnAcceptedRequest(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "runners.lock")
	f := newEfficiencyFixtureWithStep(t, false, runLockProbeStep(lock))
	holdLockFile(t, lock)
	options := f.options()
	options.RunLock = lock

	type outcome struct {
		ran bool
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		ran, err := runnerOnce(options)
		done <- outcome{ran, err}
	}()
	select {
	case result := <-done:
		if result.ran || result.err != nil {
			t.Fatalf("runner once with no request: ran=%t err=%v", result.ran, result.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the runner waited for the run lock with no accepted request")
	}
}

// TestRunnerOnceRunLockReleasedAfterAFailingStep: a failed step is still
// recorded and the run lock is released afterwards.
func TestRunnerOnceRunLockReleasedAfterAFailingStep(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "runners.lock")
	f := newEfficiencyFixtureWithStep(t, false, func(marker string) PipelineStep {
		return PipelineStep{Name: "Fail", Command: "sh", Args: []string{"-c", `printf 'executed\n' >> "$1"; exit 1`, "hn-test", marker}}
	})
	f.request(f.author, f.proposal, "test", "")
	options := f.options()
	options.RunLock = lock

	ran, err := runnerOnce(options)
	if err != nil || !ran {
		t.Fatalf("a failing step was not recorded: ran=%t err=%v", ran, err)
	}
	if !lockFileIsFree(t, lock) {
		t.Fatal("the run lock was still held after the failing run was recorded")
	}
}

// TestRunnerOnceRunHoldHeldLeavesRequestPending pins --run-hold: while another
// process holds the hold file, the accepted request runs no pipeline, records
// no result, prints the held line and frees the run lock, so the same request
// runs once the measured run ends.
func TestRunnerOnceRunHoldHeldLeavesRequestPending(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "runners.lock")
	hold := filepath.Join(t.TempDir(), "rd-measure-run.lock")
	f := newEfficiencyFixtureWithStep(t, false, runLockProbeStep(lock))
	request := f.request(f.author, f.proposal, "test", "")
	measured := holdLockFile(t, hold)
	options := f.options()
	options.RunLock = lock
	options.RunHold = hold

	var ran bool
	output, err := captureTestOutput(t, func() error {
		var runErr error
		ran, runErr = runnerOnce(options)
		return runErr
	})
	if err != nil || ran {
		t.Fatalf("a held request was reported as run: ran=%t err=%v output=%s", ran, err, output)
	}
	if want := "Runner held request " + shortID(request.ID) + ": a measured run holds " + hold; !strings.Contains(output, want) {
		t.Fatalf("missing held-request line %q in output:\n%s", want, output)
	}
	if raw, _ := os.ReadFile(f.marker); len(raw) != 0 {
		t.Fatalf("the pipeline ran while the hold file was held: %q", raw)
	}
	if !lockFileIsFree(t, lock) {
		t.Fatal("the run lock was still held after the held request ended")
	}

	if err := measured.Close(); err != nil {
		t.Fatal(err)
	}
	f.execute(options)
}

// TestRunnerOnceRunHoldFreeOrMissingRunsNormally: a hold file that exists but is
// not locked, or does not exist, lets the request run under the run lock.
func TestRunnerOnceRunHoldFreeOrMissingRunsNormally(t *testing.T) {
	for _, name := range []string{"unlocked", "missing"} {
		t.Run(name, func(t *testing.T) {
			lock := filepath.Join(t.TempDir(), "runners.lock")
			hold := filepath.Join(t.TempDir(), "rd-measure-run.lock")
			if name == "unlocked" {
				if err := os.WriteFile(hold, []byte("placeholder\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			f := newEfficiencyFixtureWithStep(t, false, runLockProbeStep(lock))
			f.request(f.author, f.proposal, "test", "")
			options := f.options()
			options.RunLock = lock
			options.RunHold = hold

			f.execute(options)
			if lines := markerLines(t, f.marker); len(lines) < 2 || lines[0] != "held" || lines[1] != "executed" {
				t.Fatalf("the pipeline step saw %v, want the run lock held and then the run", lines)
			}
		})
	}
}

// TestRunnerRunLockOptionsParse checks the command-line surface: both flags
// reach the runner options, and --run-hold needs the lock it is checked under.
func TestRunnerRunLockOptionsParse(t *testing.T) {
	f := newEfficiencyFixture(t, false)
	base := []string{"--accept-pipeline", "test", "--accept-actor", f.author.Actor}

	options, err := parseRunnerOptions("runner once", append(append([]string{}, base...), "--run-lock", "/tmp/a.lock", "--run-hold", "/tmp/b.lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	if options.RunLock != "/tmp/a.lock" || options.RunHold != "/tmp/b.lock" {
		t.Fatalf("run lock options = %q %q", options.RunLock, options.RunHold)
	}

	if _, err := parseRunnerOptions("runner once", append(append([]string{}, base...), "--run-hold", "/tmp/b.lock"), false); err == nil || !strings.Contains(err.Error(), "--run-lock") {
		t.Fatalf("--run-hold without --run-lock returned %v", err)
	}
}

// TestRunnerOnceRunLockWaitEndsWhenCancelled: a runner waiting for a measured
// run to release the run lock stops when its context ends, as runner watch
// does on SIGINT or SIGTERM, instead of waiting out the measured run.
func TestRunnerOnceRunLockWaitEndsWhenCancelled(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "runners.lock")
	f := newEfficiencyFixtureWithStep(t, false, runLockProbeStep(lock))
	f.request(f.author, f.proposal, "test", "")
	holdLockFile(t, lock)
	options := f.options()
	options.RunLock = lock
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	type outcome struct {
		ran bool
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		ran, err := runnerOnceContext(ctx, options)
		done <- outcome{ran, err}
	}()
	select {
	case result := <-done:
		if result.ran || !errors.Is(result.err, context.DeadlineExceeded) {
			t.Fatalf("waiting for the run lock returned ran=%t err=%v", result.ran, result.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the runner kept waiting for the run lock after its context ended")
	}
	if raw, _ := os.ReadFile(f.marker); len(raw) != 0 {
		t.Fatalf("the pipeline ran without the run lock: %q", raw)
	}
}
