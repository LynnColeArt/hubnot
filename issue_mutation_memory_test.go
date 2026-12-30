package main

import (
	"fmt"
	"strings"
	"testing"
)

// An issue mutation verifies run logs and audit packs while reading history
// and never uses their bytes. On this upstream the batch reader already
// verifies logs without retaining them, so the mutation's release defers
// keep the shared collectEvents paths (cmdIssue entry and nested appends)
// from re-reading every log whole. This opens an issue over a history of
// large run logs and requires the peak heap to stay well under the total
// log bytes.
func TestIssueOpenDoesNotHoldRunLogs(t *testing.T) {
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
	// Under the 1 MiB run-log bound the batch reader enforces, but 20 of
	// them still total 19 MiB, well above the peak allowance below.
	const count, logBytes = 20, 1<<20 - 4096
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
	options, err := parseIssueOptions([]string{"open", "--body", "probe", "memory probe"})
	if err != nil {
		t.Fatal(err)
	}
	var data any
	var openErr error
	baseHeap, peak, _ := peakHeapDuring(func() {
		data, openErr = executeIssueMutation(options)
	})
	if openErr != nil {
		t.Fatal(openErr)
	}
	if data == nil {
		t.Fatal("issue open returned no result")
	}
	if peak > baseHeap+16<<20 {
		t.Fatalf("issue open holds %d MB above its starting heap over %d MB of run logs", (peak-baseHeap)>>20, count*logBytes>>20)
	}
	events, err := collectEvents()
	if err != nil {
		t.Fatal(err)
	}
	var opened int
	for _, event := range events {
		if event.Event.Kind == "issue.open" && strings.Contains(event.Event.Title, "memory probe") {
			opened++
		}
	}
	if opened != 1 {
		t.Fatalf("found %d opened issues, want 1", opened)
	}
}
