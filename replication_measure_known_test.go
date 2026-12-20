package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// setupMeasureKnownFixture stages two proposals on a shared base commit:
// feature1 (firstHead) and feature2 (secondHead) are siblings, both
// children of base. The publisher pushes the actor history holding the
// first event and the first proposal ref, a fresh receiver clones the
// remote and syncs that selection, so the first proposal is accepted.
// Only then does the publisher append the second proposal event and
// push the second proposal ref; the receiver fetches the second head
// into a scratch ref with plain git fetch, leaving every accepted ref
// untouched. Measuring the second head in the receiver must therefore
// charge only what the first acceptance did not already cover.
func setupMeasureKnownFixture(t *testing.T) (firstHead, secondHead, firstProposalID, secondProposalID, aliceActor string) {
	t.Helper()
	root := t.TempDir()
	publisher := filepath.Join(root, "publisher")
	remote := filepath.Join(root, "project.git")
	receiver := filepath.Join(root, "receiver")
	if err := os.Mkdir(publisher, 0o755); err != nil {
		t.Fatal(err)
	}
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })
	mustGit(t, "-C", publisher, "init", "-q", "-b", "main")
	mustGit(t, "-C", publisher, "config", "user.name", "Measure Known")
	mustGit(t, "-C", publisher, "config", "user.email", "measure@hn.invalid")
	mustGit(t, "-C", publisher, "config", "maintenance.auto", "false")
	mustGit(t, "-C", publisher, "config", "gc.auto", "0")
	if err := os.Chdir(publisher); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "commit", "--allow-empty", "-q", "-m", "base")
	base := mustGitText(t, "rev-parse", "HEAD")
	mustGit(t, "switch", "-q", "-c", "feature1")
	mustGit(t, "commit", "--allow-empty", "-q", "-m", "first candidate")
	firstHead = mustGitText(t, "rev-parse", "HEAD")
	alice := testIdentity(t, "Alice")
	writeActiveTestIdentity(t, alice)
	aliceActor = alice.Actor
	proposalEvent, err := nextEvent(alice, "proposal.open")
	if err != nil {
		t.Fatal(err)
	}
	proposalEvent.Title = "first candidate"
	proposalEvent.Base = base
	proposalEvent.Head = firstHead
	firstStored, err := appendEvent(proposalEvent, alice)
	if err != nil {
		t.Fatal(err)
	}
	firstProposalID = firstStored.ID
	if err := createProposalRef(firstProposalID, firstHead); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "clone", "-q", "--bare", publisher, remote)
	mustGit(t, "remote", "add", "origin", remote)
	mustGit(t, "push", "-q", "origin", "main")
	for _, ref := range []string{actorRef(alice.Actor), proposalRef(firstProposalID)} {
		mustGit(t, "push", "-q", "origin", ref+":"+ref)
	}
	mustGit(t, "clone", "-q", remote, receiver)
	if err := os.Chdir(receiver); err != nil {
		t.Fatal(err)
	}
	selection := ReplicationSelection{
		Version:   replicationSelectionVersion,
		Remote:    "origin",
		Actors:    []string{alice.Actor},
		Proposals: []string{firstProposalID},
		Budgets:   defaultReplicationBudgets(),
	}
	result, err := runReplicationTransaction(selection)
	if err != nil {
		t.Fatal(err)
	}
	if result.hasFailures() {
		t.Fatalf("first sync failed: %#v", result.Outcomes)
	}
	if outcome := findOutcome(t, result.Outcomes, replicationProposal, firstProposalID); outcome.Status != replicationPromoted {
		t.Fatalf("first proposal status = %s (%s)", outcome.Status, outcome.Diagnostic)
	}
	assertRefValue(t, acceptedProposalRef("origin", firstProposalID), firstHead)

	if err := os.Chdir(publisher); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "switch", "-q", "main")
	mustGit(t, "switch", "-q", "-c", "feature2")
	mustGit(t, "commit", "--allow-empty", "-q", "-m", "second candidate")
	secondHead = mustGitText(t, "rev-parse", "HEAD")
	secondEvent, err := nextEvent(alice, "proposal.open")
	if err != nil {
		t.Fatal(err)
	}
	secondEvent.Title = "second candidate"
	secondEvent.Base = base
	secondEvent.Head = secondHead
	secondStored, err := appendEvent(secondEvent, alice)
	if err != nil {
		t.Fatal(err)
	}
	secondProposalID = secondStored.ID
	if err := createProposalRef(secondProposalID, secondHead); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{actorRef(alice.Actor), proposalRef(secondProposalID)} {
		mustGit(t, "push", "-q", "origin", ref+":"+ref)
	}
	if err := os.Chdir(receiver); err != nil {
		t.Fatal(err)
	}
	// Bring the second head's objects into the receiver without
	// accepting anything: a plain fetch into a scratch ref.
	mustGit(t, "fetch", "-q", "origin", proposalRef(secondProposalID)+":refs/measure/second")
	return firstHead, secondHead, firstProposalID, secondProposalID, aliceActor
}

func findOutcome(t *testing.T, outcomes []ReplicationOutcome, kind, id string) ReplicationOutcome {
	t.Helper()
	for _, outcome := range outcomes {
		if outcome.Kind == kind && outcome.ID == id {
			return outcome
		}
	}
	t.Fatalf("no outcome for %s %s in %#v", kind, id, outcomes)
	return ReplicationOutcome{}
}

// TestReplicationMeasureKnownExcludesAcceptedProposalHistory measures
// the second proposal after the first is accepted. The second head
// shares its base commit and empty tree with the accepted first
// proposal, so the measurement must charge only the second commit:
// the accepted first proposal ref (and the remote-tracking main branch
// at base) already cover the rest. The old code enumerated the whole
// history of the second root because it discounted only objects
// reachable from the same ref's previous accepted value.
func TestReplicationMeasureKnownExcludesAcceptedProposalHistory(t *testing.T) {
	firstHead, secondHead, firstProposalID, _, _ := setupMeasureKnownFixture(t)
	gitDir := mustGitText(t, "rev-parse", "--absolute-git-dir")
	measured, err := measureQuarantinedSelectionUnderBudgets(gitDir, gitDir, replicationProposal, secondHead, "", defaultReplicationBudgets(), "proposal second")
	if err != nil {
		t.Fatal(err)
	}
	// The second commit adds exactly one object over the accepted
	// tips: the shared empty tree is reachable from the accepted
	// first proposal, and the base commit from remote-tracking main.
	if measured.Objects != 1 {
		t.Fatalf("second proposal measured %d objects, want 1 (new commit only): %#v", measured.Objects, measured)
	}
	// Sanity: the second head really does have a parent chain that the
	// accepted tips cover, so the discount above is doing work rather
	// than measuring a rootless commit.
	parent := mustGitText(t, "rev-parse", secondHead+"^")
	if parent == "" {
		t.Fatal("second head has no parent")
	}
	if parent == secondHead {
		t.Fatalf("second head %s is its own parent", secondHead)
	}
	assertRefValue(t, acceptedProposalRef("origin", firstProposalID), firstHead)
}

// TestReplicationMeasureKnownBudgetStillRefusesNewLargeObject verifies
// that excluding already-accepted objects does not weaken budgets: a
// second proposal whose only new object exceeds the per-object budget
// is still refused, even though its shared history is already accepted.
func TestReplicationMeasureKnownBudgetStillRefusesNewLargeObject(t *testing.T) {
	_, secondHead, _, _, _ := setupMeasureKnownFixture(t)
	gitDir := mustGitText(t, "rev-parse", "--absolute-git-dir")
	sizeText, err := gitTextAt(gitDir, "cat-file", "-s", secondHead)
	if err != nil {
		t.Fatal(err)
	}
	size, err := strconv.ParseInt(sizeText, 10, 64)
	if err != nil {
		t.Fatalf("parse commit size %q: %v", sizeText, err)
	}
	budgets := defaultReplicationBudgets()
	budgets.MaxObjectBytes = size - 1
	_, err = measureQuarantinedSelectionUnderBudgets(gitDir, gitDir, replicationProposal, secondHead, "", budgets, "proposal second")
	if err == nil {
		t.Fatalf("second proposal with new commit over per-object budget was accepted")
	}
	if !strings.Contains(err.Error(), "max-object-bytes") {
		t.Fatalf("budget error = %v, want max-object-bytes", err)
	}
	budgets.MaxObjectBytes = size
	if _, err := measureQuarantinedSelectionUnderBudgets(gitDir, gitDir, replicationProposal, secondHead, "", budgets, "proposal second"); err != nil {
		t.Fatalf("second proposal at per-object budget was refused: %v", err)
	}
}
