package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupBatchFetchRemote builds a publisher with count valid actor histories,
// pushes them to a bare remote and clones a fresh receiver. All requests
// therefore need a quarantine fetch.
func setupBatchFetchRemote(t *testing.T, count int) (string, []string) {
	t.Helper()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	publisher := filepath.Join(root, "publisher")
	remote := filepath.Join(root, "project.git")
	receiver := filepath.Join(root, "receiver")
	if err := os.Mkdir(publisher, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })
	mustGit(t, "-C", publisher, "init", "-q", "-b", "main")
	mustGit(t, "-C", publisher, "config", "user.name", "Batch Publisher")
	mustGit(t, "-C", publisher, "config", "user.email", "batch@hn.invalid")
	mustGit(t, "-C", publisher, "commit", "--allow-empty", "-q", "-m", "base")
	if err := os.Chdir(publisher); err != nil {
		t.Fatal(err)
	}
	actors := make([]string, 0, count)
	for i := 0; i < count; i++ {
		identity := testIdentity(t, "Batch Actor")
		event := newEvent(identity, "issue.open", 1, "")
		event.Title = "batch fixture"
		if _, err := appendEvent(event, identity); err != nil {
			t.Fatal(err)
		}
		actors = append(actors, identity.Actor)
	}
	mustGit(t, "clone", "-q", "--bare", publisher, remote)
	mustGit(t, "remote", "add", "origin", remote)
	for _, actor := range actors {
		mustGit(t, "push", "-q", "origin", actorRef(actor)+":"+actorRef(actor))
	}
	mustGit(t, "clone", "--no-local", "-q", remote, receiver)
	if err := os.Chdir(receiver); err != nil {
		t.Fatal(err)
	}
	return root, actors
}

func batchFetchSelection(actors []string) ReplicationSelection {
	return ReplicationSelection{
		Version: replicationSelectionVersion, Remote: "origin", All: true,
		Budgets: defaultReplicationBudgets(),
	}
}

// A transaction with no memory selection never needs to know which objects
// its selections reach for memory dependencies. On a hub with 3,183
// proposals that walk re-listed the whole code history once per proposal
// and held about 600 MB of rev-list output at the catch-up's peak.
func TestReplicationWithoutMemoriesSkipsTheMemoryDependencyWalk(t *testing.T) {
	_, actors := setupBatchFetchRemote(t, 8)
	walks := 0
	replicationMemoryAvailabilityHook = func() { walks++ }
	t.Cleanup(func() { replicationMemoryAvailabilityHook = nil })
	result, err := runReplicationTransaction(batchFetchSelection(actors))
	if err != nil {
		t.Fatal(err)
	}
	if result.hasFailures() {
		t.Fatalf("sync failed: %#v", result.Outcomes)
	}
	if walks != 0 {
		t.Fatalf("the memory dependency walk ran %d times for a transaction without memories", walks)
	}
}

func TestReplicationBatchFetchCountsQuarantineFetches(t *testing.T) {
	const count = 60
	_, actors := setupBatchFetchRemote(t, count)
	var fetchCalls [][]string
	replicationFetchHook = func(refspecs []string) {
		fetchCalls = append(fetchCalls, append([]string(nil), refspecs...))
	}
	t.Cleanup(func() { replicationFetchHook = nil })
	result, err := runReplicationTransaction(batchFetchSelection(actors))
	if err != nil {
		t.Fatal(err)
	}
	if result.hasFailures() {
		t.Fatalf("sync of %d batch actors failed: %#v", count, result.Outcomes)
	}
	limit := (count+replicationFetchBatchSize-1)/replicationFetchBatchSize + 2
	if len(fetchCalls) == 0 || len(fetchCalls) > limit {
		t.Fatalf("quarantine fetch ran %d times for %d requests, want at most %d (batched fetches plus a small constant): %v",
			len(fetchCalls), count, limit, fetchCalls)
	}
	total := 0
	for _, call := range fetchCalls {
		total += len(call)
	}
	if total != count {
		t.Fatalf("fetch refspecs total %d, want %d", total, count)
	}
}

func TestReplicationBatchFetchBadRefFallsBackPerRef(t *testing.T) {
	const count = 6
	_, actors := setupBatchFetchRemote(t, count)
	// The batch fetch fails once (as if one ref vanished between the
	// advertisement and the fetch); the per-ref retry must promote every
	// other actor and fail only the target.
	target := actors[2]
	failedOnce := false
	replicationFetchHook = func(refspecs []string) {
		if len(refspecs) > 1 && !failedOnce {
			failedOnce = true
			// Delete the target ref from the bare remote before git runs,
			// so the batch fetch fails and only the per-ref fallback
			// reaches it.
			remoteURL, err := gitText("remote", "get-url", "origin")
			if err != nil {
				t.Fatalf("get remote url: %v", err)
			}
			if _, err := gitInput(nil, nil, "--git-dir="+remoteURL, "update-ref", "-d", actorRef(target)); err != nil {
				t.Fatalf("setup delete of remote actor ref: %v", err)
			}
		}
	}
	t.Cleanup(func() { replicationFetchHook = nil })
	result, err := runReplicationTransaction(batchFetchSelection(actors))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Outcomes) == 0 {
		t.Fatal("transaction produced no outcomes")
	}
	if !failedOnce {
		t.Fatal("test hook never saw a multi-refspec batch fetch")
	}
	for _, outcome := range result.Outcomes {
		if outcome.ID == target {
			if outcome.Status == replicationPromoted {
				t.Fatalf("vanished ref %s was promoted", target)
			}
			if !strings.Contains(outcome.Diagnostic, "failed exact fetch") {
				t.Fatalf("bad ref diagnostic = %q, want today's 'failed exact fetch' message", outcome.Diagnostic)
			}
		} else if outcome.Status != replicationPromoted {
			t.Fatalf("actor %s outcome = %s (%s), want promoted; full outcomes: %#v", outcome.ID, outcome.Status, outcome.Diagnostic, result.Outcomes)
		}
	}
}
