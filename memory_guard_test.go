package main

// Regression guard for the history-reader memory blowup: reading accepted
// history (proposal list/status, audit listing) must not retain attachment
// payloads. The original defect loaded every run/audit log into the process,
// so memory scaled with the sum of all CI logs (multi-GB on active machines).
//
// The fixture is small on purpose: 8 results x 256 KiB logs must not move RSS
// by more than 48 MiB. Before the fix this fixture pushed a single
// `audit rule list` well past 100 MiB.
import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func processPeakRSSKB(t *testing.T) int64 {
	status, err := os.ReadFile(filepath.Join("/proc", "self", "status"))
	if err != nil {
		t.Skipf("read /proc/self/status: %v", err)
	}
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "VmHWM:") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				t.Fatalf("malformed VmHWM line %q", line)
			}
			value, err := strconvParseKB(fields[1])
			if err != nil {
				t.Fatalf("parse VmHWM: %v", err)
			}
			return value
		}
	}
	t.Skip("no VmHWM in /proc/self/status")
	return 0
}

func strconvParseKB(raw string) (int64, error) {
	var value int64
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			break
		}
		value = value*10 + int64(c-'0')
	}
	return value, nil
}

func TestHistoryReadsDoNotRetainAttachments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/proc")
	}
	dir := t.TempDir()
	withTestDirectory(t, dir)
	mustGit(t, "init", "-q", "-b", "main")
	mustGit(t, "config", "user.name", "Memory Guard")
	mustGit(t, "config", "user.email", "guard@example.invalid")
	identity := testIdentity(t, "Memory Guard")
	writeTestPolicy(t, ".", PolicyDocument{
		Version:     policyVersion,
		Maintainers: []string{identity.Actor},
		Proposals:   ProposalPolicy{RequiredAccepts: 1},
		Pipelines:   map[string]PipelinePolicy{"perf": {RequiredResults: 1, TrustedRunners: []string{identity.Actor}}},
	})
	mustGit(t, "add", ".hn/policy.json")
	mustGit(t, "commit", "-qm", "policy")
	base := mustGitText(t, "rev-parse", "HEAD")
	mustGit(t, "commit", "--allow-empty", "-qm", "candidate")
	head := mustGitText(t, "rev-parse", "HEAD")

	open, err := nextEvent(identity, "proposal.open")
	if err != nil {
		t.Fatal(err)
	}
	open.Title = "Memory guard proposal"
	open.Base = base
	open.Head = head
	stored, err := appendEvent(open, identity)
	if err != nil {
		t.Fatal(err)
	}
	logPayload := make([]byte, 256*1024)
	for i := range logPayload {
		logPayload[i] = byte('a' + i%26)
	}
	for index := 0; index < 8; index++ {
		request, err := nextEvent(identity, "run.request")
		if err != nil {
			t.Fatal(err)
		}
		request.Subject = stored.ID
		request.Pipeline = "perf"
		request.Definition = eventID([]byte("definition"))
		request.Commit = head
		request_event, err := appendEvent(request, identity)
		if err != nil {
			t.Fatal(err)
		}
		result, err := nextEvent(identity, "run.result")
		if err != nil {
			t.Fatal(err)
		}
		result.Subject = request_event.ID
		result.Pipeline = "perf"
		result.Definition = eventID([]byte("definition"))
		result.Commit = head
		result.Outcome = "passed"
		result.Log = eventID(logPayload)
		result.DurationMS = 1
		result.Backend = "sandbox"
		result.Platform = "linux/amd64"
		result.Runner = "hn/memory-guard"
		if _, err := appendEventWithAttachments(result, identity, map[string][]byte{"log.txt": logPayload}); err != nil {
			t.Fatal(err)
		}
	}

	before := processPeakRSSKB(t)
	governed, err := collectGovernedEvents()
	if err != nil {
		t.Fatal(err)
	}
	readEvents = governed
	for index, event := range governed {
		if event.Event.Kind == "run.result" {
			firstResultIndex = index
			readEventsSeen++
		}
	}
	if _, err := collectEvents(); err != nil {
		t.Fatal(err)
	}
	after := processPeakRSSKB(t)
	growth := after - before
	// Events must be complete but payload-free: attachments are absent.
	results := 0
	for _, event := range readEvents {
		if event.Event.Kind != "run.result" {
			continue
		}
		results++
		if len(event.Attachments) != 0 {
			t.Fatalf("history read retained %d attachment bytes for %s", len(event.Attachments), shortID(event.ID))
		}
	}
	if results == 0 {
		t.Fatalf("no run results collected")
	}
	_ = readEventsSeen

	// Explicit content loading still works and re-verifies the digest.
	result := &readEvents[firstResultIndex]
	if err := loadStoredAttachmentsAt("", result.Commit, result); err != nil {
		t.Fatalf("lazy attachment load: %v", err)
	}
	if len(result.Attachments["log.txt"]) != len(logPayload) {
		t.Fatalf("lazy load returned %d bytes, want %d", len(result.Attachments["log.txt"]), len(logPayload))
	}
	if eventID(result.Attachments["log.txt"]) != result.Event.Log {
		t.Fatalf("lazy load digest does not match the signed claim")
	}
	if growth > 48*1024 {
		t.Fatalf("history read grew peak RSS by %d KiB (limit 49152 KiB): attachments are being retained", growth)
	}
}

var readEvents []StoredEvent
var readEventsSeen int
var firstResultIndex int
