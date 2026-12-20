package main

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"strings"
	"testing"
)

// The reads behind a proposal list, status or run list verify every run log
// and audit pack of the whole event history. They need the verdict, never the
// bytes: a clone that has run for weeks holds hundreds of megabytes of them,
// and each was kept twice, once in the process-wide Git read cache and once on
// the event.

type runLogFixture struct {
	results []*StoredEvent
	logs    []string
}

// A proposal with count run requests, each answered with a result carrying its
// own log of about logBytes.
func setupRunLogFixture(t *testing.T, count, logBytes int) runLogFixture {
	t.Helper()
	inReplicationTestRepository(t)
	mustGit(t, "commit", "--allow-empty", "-q", "-m", "candidate")
	base := mustGitText(t, "rev-parse", "HEAD~1")
	head := mustGitText(t, "rev-parse", "HEAD")
	actor := testIdentity(t, "Log Writer")
	proposalEvent := newEvent(actor, "proposal.open", 1, "")
	proposalEvent.Title, proposalEvent.Base, proposalEvent.Head = "logs", base, head
	proposal, err := appendEvent(proposalEvent, actor)
	if err != nil {
		t.Fatal(err)
	}
	var fixture runLogFixture
	for index := range count {
		requestEvent, err := nextEvent(actor, "run.request")
		if err != nil {
			t.Fatal(err)
		}
		requestEvent.Subject, requestEvent.Pipeline, requestEvent.Commit = proposal.ID, "check", head
		requestEvent.Definition = eventID([]byte(fmt.Sprintf("definition %d", index)))
		request, err := appendEvent(requestEvent, actor)
		if err != nil {
			t.Fatal(err)
		}
		log := fmt.Sprintf("begin log %d\n", index) + strings.Repeat(fmt.Sprintf("line of log %d padded out to a fixed width .....\n", index), logBytes/50) + fmt.Sprintf("end log %d\n", index)
		resultEvent, err := nextEvent(actor, "run.result")
		if err != nil {
			t.Fatal(err)
		}
		resultEvent.Subject, resultEvent.Pipeline, resultEvent.Definition, resultEvent.Commit = request.ID, "check", request.Event.Definition, head
		resultEvent.Outcome, resultEvent.Log = "passed", eventID([]byte(log))
		resultEvent.Backend, resultEvent.Platform, resultEvent.Runner = "sandbox", "test/test", "hn/test"
		result, err := appendEventWithAttachments(resultEvent, actor, map[string][]byte{"log.txt": []byte(log)})
		if err != nil {
			t.Fatal(err)
		}
		fixture.results = append(fixture.results, result)
		fixture.logs = append(fixture.logs, log)
	}
	return fixture
}

func TestCollectEventsVerifiesRunLogsWithoutKeepingThem(t *testing.T) {
	releaseAttachmentsForTest(t)
	fixture := setupRunLogFixture(t, 6, 1<<20)
	runtime.GC()
	base := heapObjectBytes()
	events, err := collectEvents()
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	retained := heapObjectBytes()
	runtime.KeepAlive(events)
	logs := 0
	for _, event := range events {
		if event.Event.Kind == "run.result" {
			logs++
		}
	}
	if logs != len(fixture.results) {
		t.Fatalf("collected %d run results, want %d", logs, len(fixture.results))
	}
	if retained > base+2<<20 {
		t.Fatalf("collecting the events of 6 MB of run logs holds %d MB", (retained-base)>>20)
	}
}

func TestRunLogsStillPrintsTheVerifiedLog(t *testing.T) {
	// Under the 64 KB of a pipe: captureStdout reads only after the command ends.
	fixture := setupRunLogFixture(t, 3, 40<<10)
	for index, result := range fixture.results {
		var runErr error
		output := captureStdout(t, func() { runErr = cmdRunLogs(result.ID) })
		if runErr != nil {
			t.Fatalf("run logs %d: %v", index, runErr)
		}
		if output != fixture.logs[index] {
			t.Fatalf("run logs %d printed %d bytes, want the %d-byte log", index, len(output), len(fixture.logs[index]))
		}
	}
}

func TestCollectedRunResultsLoadTheirExactLogOnDemand(t *testing.T) {
	releaseAttachmentsForTest(t)
	fixture := setupRunLogFixture(t, 4, 1<<20)
	events, err := collectEvents()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, event := range events {
		if event.Event.Kind != "run.result" {
			continue
		}
		for index, result := range fixture.results {
			if result.ID != event.ID {
				continue
			}
			found++
			log, ok, err := event.Attachment("log.txt")
			if err != nil || !ok || string(log) != fixture.logs[index] {
				t.Fatalf("log of %s: %d bytes, found %v, %v; want the %d-byte log", shortID(event.ID), len(log), ok, err, len(fixture.logs[index]))
			}
			if _, ok, err := event.Attachment("audit.pack"); ok || err != nil {
				t.Fatalf("a run result has no audit pack: found %v, %v", ok, err)
			}
		}
	}
	if found != len(fixture.results) {
		t.Fatalf("collected %d of %d run results", found, len(fixture.results))
	}
}

// A log that does not match the digest the event signed must fail when a
// reader asks for it, as it did when the event was loaded. The event here
// points at the commit of another run result, whose log has a different digest.
func TestReleasedRunLogIsRecheckedWhenRead(t *testing.T) {
	releaseAttachmentsForTest(t)
	fixture := setupRunLogFixture(t, 2, 4<<10)
	events, err := collectEvents()
	if err != nil {
		t.Fatal(err)
	}
	var first, second StoredEvent
	for _, event := range events {
		switch event.ID {
		case fixture.results[0].ID:
			first = event
		case fixture.results[1].ID:
			second = event
		}
	}
	if first.ID == "" || second.ID == "" {
		t.Fatal("run results not collected")
	}
	if log, ok, err := first.Attachment("log.txt"); err != nil || !ok || string(log) != fixture.logs[0] {
		t.Fatalf("genuine log: found %v, %v", ok, err)
	}
	first.Commit = second.Commit
	if _, ok, err := first.Attachment("log.txt"); err == nil || ok {
		t.Fatalf("a log that does not match its signed digest was returned: found %v, %v", ok, err)
	}
}

// Audit facts carry a snapshot pack of megabytes each. Collecting them
// verifies every pack, member and log, then holds none of the bytes.
func TestCollectEventsVerifiesAuditPacksWithoutKeepingThem(t *testing.T) {
	releaseAttachmentsForTest(t)
	_, id, at := auditFixture(t)
	auditAuthorizeFixture(t, id, at)
	const packs, packBytes = 4, 3 << 20
	var requests []*StoredEvent
	for index := range packs {
		mustGit(t, "switch", "-qc", fmt.Sprintf("snapshot-%d", index))
		random := make([]byte, packBytes)
		rand.New(rand.NewSource(int64(index + 1))).Read(random)
		if err := os.WriteFile("random.bin", random, 0644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, "add", "random.bin")
		mustGit(t, "commit", "-qm", fmt.Sprintf("snapshot %d", index))
		target := mustGitText(t, "rev-parse", "HEAD")
		mustGit(t, "switch", "-q", "main")
		request, err := AuditRequest(target, "check", "", id)
		if err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	// The fixture's returned events keep their pack bytes; the measurement
	// is about collection, so re-read each pack from Git instead of keeping
	// the fixture copies.
	requestIDs := make([]string, 0, len(requests))
	for _, request := range requests {
		requestIDs = append(requestIDs, request.ID)
	}
	requests = nil
	runtime.GC()
	base := heapObjectBytes()
	events, err := collectEvents()
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	retained := heapObjectBytes()
	runtime.KeepAlive(events)
	if retained > base+3<<20 {
		t.Fatalf("collecting %d audit packs of about %d MB holds %d MB", packs, packBytes>>20, (retained-base)>>20)
	}
	for _, id := range requestIDs {
		matched := false
		for _, event := range events {
			if event.ID != id {
				continue
			}
			matched = true
			got, ok, err := event.Attachment("audit.pack")
			if err != nil || !ok || len(got) < packBytes {
				t.Fatalf("audit.pack of %s: %d bytes, found %v, %v; want at least %d bytes", shortID(event.ID), len(got), ok, err, packBytes)
			}
			// The pack must be the same bytes the request signed: re-read the
			// original event through the normal path and compare.
			releaseCollectedAttachments = false
			stored, err := loadStoredEvent(event.Commit)
			releaseCollectedAttachments = true
			if err != nil {
				t.Fatal(err)
			}
			// loadStoredEvent returns the verified bytes on the event.
			want, ok, err := stored.Attachment("audit.pack")
			if err != nil || !ok {
				t.Fatalf("stored audit.pack of %s: found %v, %v", shortID(event.ID), ok, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("audit.pack of %s does not match the stored event", shortID(event.ID))
			}
		}
		if !matched {
			t.Fatalf("request %s was not collected", shortID(id))
		}
	}
}

// releaseAttachmentsForTest turns on what proposal list, proposal status and
// run list do: collection drops verified attachment bytes.
func releaseAttachmentsForTest(t *testing.T) {
	t.Helper()
	releaseCollectedAttachments = true
	t.Cleanup(func() { releaseCollectedAttachments = false })
}

// The release is scoped to the commands that only list and report: it is on
// while they run and off again after, and what they print does not change.
func TestReleaseAttachmentsDuringRestoresThePreviousSetting(t *testing.T) {
	if releaseCollectedAttachments {
		t.Fatal("attachments are released outside the list and status commands")
	}
	restore := releaseAttachmentsDuring()
	if !releaseCollectedAttachments {
		t.Fatal("releaseAttachmentsDuring left the release off")
	}
	nested := releaseAttachmentsDuring()
	nested()
	if !releaseCollectedAttachments {
		t.Fatal("a nested scope turned the outer release off")
	}
	restore()
	if releaseCollectedAttachments {
		t.Fatal("the release stayed on after the command")
	}
}

func TestListCommandsPrintTheSameWithReleasedAttachments(t *testing.T) {
	setupRunLogFixture(t, 3, 40<<10)
	for name, run := range map[string]func() error{
		"run list":      func() error { return cmdRun([]string{"list"}) },
		"proposal list": func() error { return cmdProposal([]string{"list"}) },
	} {
		var runErr error
		got := captureStdout(t, func() { runErr = run() })
		if runErr != nil {
			t.Fatalf("%s: %v", name, runErr)
		}
		if releaseCollectedAttachments {
			t.Fatalf("%s left the attachment release on", name)
		}
		// The same read with every attachment held, as other commands do.
		var want string
		switch name {
		case "run list":
			want = captureStdout(t, func() { runErr = cmdRunList() })
		default:
			want = captureStdout(t, func() { runErr = cmdProposalList() })
		}
		if runErr != nil || got != want || got == "" {
			t.Fatalf("%s output changed with released attachments (%v):\n%s\nwant\n%s", name, runErr, got, want)
		}
	}
}
