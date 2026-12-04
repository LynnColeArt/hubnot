package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A Git files-backend reader can observe this intermediate advertisement even
// during an atomic push. Refusal must preserve authority and ordinary recovery.
func TestSyncIncompleteAdvertisementRecoversWithSavedSelection(t *testing.T) {
	binary := buildOperationalBinary(t)
	_, actor, _, root := setupSingleActorReplication(t)
	receiver, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(filepath.Join(root, "publisher")); err != nil {
		t.Fatal(err)
	}
	base := mustGitText(t, "rev-parse", "HEAD")
	mustGit(t, "commit", "--allow-empty", "-qm", "Publication candidate")
	head := mustGitText(t, "rev-parse", "HEAD")
	event, err := nextEvent(actor, "proposal.open")
	if err != nil {
		t.Fatal(err)
	}
	event.Title, event.Base, event.Head = "Concurrent publication", base, head
	proposal, err := appendEvent(event, actor)
	if err != nil {
		t.Fatal(err)
	}
	if err = createProposalRef(proposal.ID, head); err != nil {
		t.Fatal(err)
	}
	// Deliberately hold the receiver at the actor-visible/code-absent state.
	mustGit(t, "push", "-q", "origin", actorRef(actor.Actor)+":"+actorRef(actor.Actor))
	if err = os.Chdir(receiver); err != nil {
		t.Fatal(err)
	}
	invoke := func(ok bool, args ...string) string {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Env = operationalTestEnvironment(t.TempDir())
		out, e := cmd.CombinedOutput()
		if (e == nil) != ok {
			t.Fatalf("hn %q: %v %s", args, e, out)
		}
		return string(out)
	}
	invoke(true, "replication", "select", "origin", "--all")
	selectionPath, err := replicationSelectionPath("origin")
	if err != nil {
		t.Fatal(err)
	}
	selection, err := os.ReadFile(selectionPath)
	if err != nil {
		t.Fatal(err)
	}
	out := invoke(false, "sync", "origin")
	for _, required := range []string{"dependency-missing", proposal.ID, "publication may be in progress", "same saved selection"} {
		if !strings.Contains(out, required) {
			t.Fatalf("missing %q: %s", required, out)
		}
	}
	if strings.Contains(out, "--proposal") {
		t.Fatal("in-progress all-selection was told to change selectors", out)
	}
	assertRefAbsent(t, acceptedActorRef("origin", actor.Actor))
	assertRefAbsent(t, acceptedProposalRef("origin", proposal.ID))
	if err = os.Chdir(filepath.Join(root, "publisher")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "push", "-q", "origin", proposalRef(proposal.ID)+":"+proposalRef(proposal.ID))
	if err = os.Chdir(receiver); err != nil {
		t.Fatal(err)
	}
	invoke(true, "sync", "origin")
	assertRefValue(t, acceptedActorRef("origin", actor.Actor), proposal.Commit)
	assertRefValue(t, acceptedProposalRef("origin", proposal.ID), head)
	refs := mustGitText(t, "for-each-ref", "--format=%(refname) %(objectname)")
	invoke(true, "sync", "origin")
	if after := mustGitText(t, "for-each-ref", "--format=%(refname) %(objectname)"); after != refs {
		t.Fatal("retry changed signed refs")
	}
	after, err := os.ReadFile(selectionPath)
	if err != nil || !bytes.Equal(selection, after) {
		t.Fatal("ordinary recovery changed saved selection", err)
	}
}
