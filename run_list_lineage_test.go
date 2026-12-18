package main

import (
	"fmt"
	"strings"
	"testing"
)

// runListRow returns the exact `hn run list` line printed for request.
func runListRow(t *testing.T, request *StoredEvent) string {
	t.Helper()
	output, err := captureTestOutput(t, cmdRunList)
	if err != nil {
		t.Fatalf("run list failed: %v\n%s", err, output)
	}
	prefix := shortID(request.ID) + "  "
	var rows []string
	for _, line := range strings.Split(strings.TrimRight(output, "\n"), "\n") {
		if strings.HasPrefix(line, prefix) {
			rows = append(rows, line)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("run list has %d rows for %s, want 1:\n%s", len(rows), shortID(request.ID), output)
	}
	return rows[0]
}

func wantRunListRow(request *StoredEvent, status string) string {
	return fmt.Sprintf("%s  %-16s  %s  %s", shortID(request.ID), oneLine(request.Event.Pipeline), shortOID(request.Event.Commit), status)
}

func TestRunListMarksResultlessRequestsThatCanNeverRun(t *testing.T) {
	for _, kind := range []string{"superseded", "merged", "closed", "conflicted"} {
		t.Run(kind, func(t *testing.T) {
			f := newEfficiencyFixture(t, false)
			dead := f.request(f.author, f.proposal, "test", "")
			var also *StoredEvent
			var alsoWant, want string
			switch kind {
			case "superseded":
				f.revision()
				want = "skipped: proposal superseded"
			case "merged":
				f.merge(f.proposal)
				want = "skipped: proposal merged"
			case "closed":
				revision := f.revision()
				also = f.request(f.author, revision, "test", "")
				f.merge(revision)
				want, alsoWant = "skipped: lineage closed", "skipped: proposal merged"
			case "conflicted":
				a, b := f.revision(), f.revision()
				f.merge(a)
				f.merge(b)
				want = "skipped: lineage merge conflict"
			}
			active := appendPolicyTestProposal(t, f.author, f.base, f.head, "Independent active candidate")
			control := f.request(f.author, active, "test", "")

			if got, wantRow := runListRow(t, dead), wantRunListRow(dead, want); got != wantRow {
				t.Fatalf("row = %q, want %q", got, wantRow)
			}
			if also != nil {
				if got, wantRow := runListRow(t, also), wantRunListRow(also, alsoWant); got != wantRow {
					t.Fatalf("row = %q, want %q", got, wantRow)
				}
			}
			if got, wantRow := runListRow(t, control), wantRunListRow(control, "pending"); got != wantRow {
				t.Fatalf("active request row = %q, want %q", got, wantRow)
			}
		})
	}
}

func TestRunListKeepsRealResultsAndWithdrawalOnRequestsThatCanNeverRun(t *testing.T) {
	f := newEfficiencyFixture(t, false)
	resulted := f.request(f.author, f.proposal, "test", "")
	withdrawn := f.request(f.author, f.proposal, "test", "")
	f.result(f.trustedA, resulted, "passed")
	f.result(f.trustedB, resulted, "failed")
	withdrawal := appendWithdrawal(t, f.author, withdrawn, "operator changed intent")
	f.revision()

	if got, want := runListRow(t, resulted), wantRunListRow(resulted, "passed=1 failed=1"); got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
	status := fmt.Sprintf("withdrawn (%s); request=%s; passed=0 failed=0", withdrawal.ID, withdrawn.ID)
	if got, want := runListRow(t, withdrawn), wantRunListRow(withdrawn, status); got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}

	f.merge(f.revision())
	if got, want := runListRow(t, resulted), wantRunListRow(resulted, "passed=1 failed=1"); got != want {
		t.Fatalf("row after lineage closed = %q, want %q", got, want)
	}
	if got, want := runListRow(t, withdrawn), wantRunListRow(withdrawn, status); got != want {
		t.Fatalf("row after lineage closed = %q, want %q", got, want)
	}
}

func TestRunListLeavesUncertainRequestsPending(t *testing.T) {
	f := newEfficiencyFixture(t, true)
	first := f.request(f.author, f.proposal, "test", "")
	second := f.request(f.author, f.proposal, "test", "")
	f.result(f.trustedA, first, "passed")
	f.result(f.trustedB, first, "passed")
	waiting := f.request(f.author, f.proposal, "test", "")
	// The trusted threshold is satisfied, which only makes the runner decline to
	// start new work for now. It is not a permanent state of the request.
	if got, want := runListRow(t, waiting), wantRunListRow(waiting, "pending"); got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
	if got, want := runListRow(t, second), wantRunListRow(second, "pending"); got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
	if got, want := runListRow(t, first), wantRunListRow(first, "passed=2 failed=0"); got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}

	// Superseding the proposal later is permanent, so the same request flips.
	f.revision()
	if got, want := runListRow(t, waiting), wantRunListRow(waiting, "skipped: proposal superseded"); got != want {
		t.Fatalf("row = %q, want %q", got, want)
	}
}

func TestRunListClassificationFailsOpenWithoutUsableLineage(t *testing.T) {
	fixture := newLineageTestFixture()
	request := StoredEvent{ID: eventID([]byte("request")), Event: Event{Kind: "run.request", Subject: fixture.root.ID, Pipeline: "test"}}
	unknown := StoredEvent{ID: eventID([]byte("unknown")), Event: Event{Kind: "run.request", Subject: eventID([]byte("never-recorded")), Pipeline: "test"}}
	index, err := buildLineageIndex(fixture.events)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture root has no signed head, so a request carrying one cannot be
	// tied to it; with no head either, the superseded root is classified.
	if got := runRequestListStatus(index, &request, 0, 0); got != "skipped: proposal superseded" {
		t.Fatalf("status = %q, want skipped: proposal superseded", got)
	}
	request.Event.Commit = "0123456789abcdef0123456789abcdef01234567"
	for name, got := range map[string]string{
		"no index":            runRequestListStatus(nil, &request, 0, 0),
		"head mismatch":       runRequestListStatus(index, &request, 0, 0),
		"unresolved proposal": runRequestListStatus(index, &unknown, 0, 0),
	} {
		if got != "pending" {
			t.Errorf("%s: status = %q, want pending", name, got)
		}
	}
	request.Event.Commit = ""
	if got := runRequestListStatus(index, &request, 1, 0); got != "passed=1 failed=0" {
		t.Fatalf("real result status = %q, want passed=1 failed=0", got)
	}
}
