package main

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"
)

// runnerOnceContext syncs and then calls collectEvents to decide what to run.
// That scan needs only event metadata: the runner never reads a run log.
// Before the fix it called collectEvents with attachment release off, so
// every historical run log was read whole and held for the whole scan
// (2,792 MB peak on the real gate-runner clone). This drives the real
// runnerOnceContext over a history of large logs with no pending request
// and requires its peak heap to stay well under the total log bytes.
func TestRunnerOnceCollectEventsDoesNotHoldRunLogs(t *testing.T) {
	inReplicationTestRepository(t)
	identity, _, err := createIdentity("Runner")
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, "commit", "--allow-empty", "-q", "-m", "candidate")
	base := mustGitText(t, "rev-parse", "HEAD~1")
	head := mustGitText(t, "rev-parse", "HEAD")
	proposalEvent := newEvent(identity, "proposal.open", 1, "")
	proposalEvent.Title, proposalEvent.Base, proposalEvent.Head = "logs", base, head
	proposal, err := appendEvent(proposalEvent, identity)
	if err != nil {
		t.Fatal(err)
	}
	if err := createProposalRef(proposal.ID, head); err != nil {
		t.Fatal(err)
	}
	// Under the 1 MiB run-log bound the batch reader enforces, but 10 of
	// them still total 9 MiB, well above the peak allowance below.
	const count, logBytes = 10, 1<<20 - 4096
	for index := range count {
		requestEvent, err := nextEvent(identity, "run.request")
		if err != nil {
			t.Fatal(err)
		}
		requestEvent.Subject, requestEvent.Pipeline, requestEvent.Commit = proposal.ID, "check", head
		requestEvent.Definition = eventID([]byte(fmt.Sprintf("definition %d", index)))
		request, err := appendEvent(requestEvent, identity)
		if err != nil {
			t.Fatal(err)
		}
		log := fmt.Sprintf("begin log %d\n", index) + strings.Repeat(fmt.Sprintf("line of log %d padded out to a fixed width .....\n", index), logBytes/50) + fmt.Sprintf("end log %d\n", index)
		resultEvent, err := nextEvent(identity, "run.result")
		if err != nil {
			t.Fatal(err)
		}
		resultEvent.Subject, resultEvent.Pipeline, resultEvent.Definition, resultEvent.Commit = request.ID, "check", request.Event.Definition, head
		resultEvent.Outcome, resultEvent.Log = "passed", eventID([]byte(log))
		resultEvent.Backend, resultEvent.Platform, resultEvent.Runner = "sandbox", "test/test", "hn/test"
		if _, err := appendEventWithAttachments(resultEvent, identity, map[string][]byte{"log.txt": []byte(log)}); err != nil {
			t.Fatal(err)
		}
	}
	remote := t.TempDir() + "/remote.git"
	mustGit(t, "init", "-q", "--bare", remote)
	mustGit(t, "remote", "add", "origin", remote)
	selection := ReplicationSelection{
		Version: replicationSelectionVersion, Remote: "origin", All: true,
		Budgets: defaultReplicationBudgets(),
	}
	if err := saveReplicationSelection(selection); err != nil {
		t.Fatal(err)
	}

	var ran bool
	var runErr error
	baseHeap, peak, _ := peakHeapDuring(func() {
		ran, runErr = runnerOnceContext(context.Background(), runnerOptions{
			Remote:        "origin",
			Pipeline:      "no-such-pipeline",
			AcceptedActor: identity.Actor,
			Backend:       hostBackend{},
		})
	})
	if runErr != nil {
		t.Fatal(runErr)
	}
	if ran {
		t.Fatal("runner ran a request for a pipeline that was never requested")
	}
	if peak > baseHeap+4<<20 {
		t.Fatalf("runner once holds %d MB above its starting heap while scanning %d MB of run logs", (peak-baseHeap)>>20, count*logBytes>>20)
	}
}

// peakHeapDuring returns the live heap before fn, the highest live heap
// sampled while it ran, and what was still live when it returned.
func peakHeapDuring(fn func()) (base, peak, retained uint64) {
	previous := debug.SetGCPercent(10)
	defer debug.SetGCPercent(previous)
	runtime.GC()
	base = heapObjectBytes()
	var mutex sync.Mutex
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(500 * time.Microsecond):
				current := heapObjectBytes()
				mutex.Lock()
				peak = max(peak, current)
				mutex.Unlock()
			}
		}
	}()
	fn()
	close(stop)
	<-stopped
	runtime.GC()
	retained = heapObjectBytes()
	mutex.Lock()
	defer mutex.Unlock()
	return base, peak, retained
}
