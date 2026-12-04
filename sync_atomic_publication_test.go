package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncAtomicPublicationRefusalPreservesAdvertisement(t *testing.T) {
	selection, actor, original, root := setupSingleActorReplication(t)
	if _, err := runReplicationTransaction(selection); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(root, "project.git")
	// An independent new actor is eligible for publication, but the remote's
	// existing actor diverges. A failed multi-ref push must publish neither.
	mustGit(t, "update-ref", actorRef(actor.Actor), original.Commit)
	newActor := testIdentity(t, "New publisher")
	newer := appendPublicationIssue(t, newActor, "New actor")
	proposalRef := "refs/hn/proposals/" + strings.Repeat("a", 64)
	mustGit(t, "update-ref", proposalRef, newer.Commit)
	mustGit(t, "--git-dir="+remote, "update-ref", proposalRef, original.Commit)
	before := mustGitText(t, "--git-dir="+remote, "for-each-ref", "--format=%(refname) %(objectname)")
	if err := publishLocalFacts("origin", nil); err == nil {
		t.Fatal("divergent publication accepted")
	}
	after := mustGitText(t, "--git-dir="+remote, "for-each-ref", "--format=%(refname) %(objectname)")
	if after != before || strings.Contains(after, newer.Commit) {
		t.Fatal("failed publication partially advanced remote")
	}
	// Remove the conflict, then use the ordinary public operation to recover.
	mustGit(t, "--git-dir="+remote, "update-ref", "-d", proposalRef)
	if err := publishLocalFacts("origin", nil); err != nil {
		t.Fatal(err)
	}
	assertPublishedActor(t, remote, newActor.Actor, newer.Commit)
}

func TestSyncAtomicPublicationTransportSupportRequired(t *testing.T) {
	_, actor, original, root := setupSingleActorReplication(t)
	// The fixture starts in the receiver. Publish a local actor not yet present.
	seat := testIdentity(t, "Atomic-only publisher")
	appendPublicationIssue(t, seat, "New fact")
	remote := filepath.Join(root, "project.git")
	mustGit(t, "--git-dir="+remote, "config", "receive.advertiseAtomic", "false")
	before := mustGitText(t, "--git-dir="+remote, "for-each-ref", "--format=%(refname) %(objectname)")
	if err := publishLocalFacts("origin", nil); err == nil {
		t.Fatal("unsupported remote silently used partial publication")
	}
	if after := mustGitText(t, "--git-dir="+remote, "for-each-ref", "--format=%(refname) %(objectname)"); after != before {
		t.Fatal("unsupported transport changed advertisement")
	}
	assertPublishedActor(t, remote, actor.Actor, original.Commit)
	if _, err := os.Stat(remote); err != nil {
		t.Fatal(err)
	}
}
