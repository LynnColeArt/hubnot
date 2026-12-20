package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"testing"
	"time"
)

// A clone that has synced for weeks holds thousands of transaction receipts,
// and a receipt records one outcome per ref it examined, so the outcomes are
// most of the journal. Reading the acceptance state needs the receipt's state,
// remote and object lists, never its outcomes.

func syntheticReceiptOutcomes(count int) []ReplicationOutcome {
	outcomes := make([]ReplicationOutcome, count)
	for index := range outcomes {
		outcomes[index] = ReplicationOutcome{
			Kind: replicationActor, ID: fmt.Sprintf("%064x", index), Status: replicationFetched,
			Measurements: ReplicationMeasurements{Events: int64(index), Objects: 4, TotalBytes: 3104},
		}
	}
	return outcomes
}

func syntheticObject(seed int) string { return fmt.Sprintf("%040x", seed+1) }

func writeSyntheticReceipt(t testing.TB, gitDir string, record replicationTransactionRecord) {
	t.Helper()
	directory := replicationTransactionsPath(gitDir)
	if err := ensureReplicationStateDirectory(gitDir, directory); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeSyntheticReceiptBytes(t, gitDir, record.ID, encoded)
}

func writeSyntheticReceiptBytes(t testing.TB, gitDir, id string, encoded []byte) {
	t.Helper()
	directory := replicationTransactionsPath(gitDir)
	if err := ensureReplicationStateDirectory(gitDir, directory); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(filepath.Join(directory, id+".json"), append(encoded, '\n')); err != nil {
		t.Fatal(err)
	}
}

func writeSyntheticAnchor(t testing.TB, gitDir string, anchor replicationPendingAnchor) {
	t.Helper()
	directory := replicationAnchorsPath(gitDir)
	if err := ensureReplicationStateDirectory(gitDir, directory); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(anchor)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFileAtomic(filepath.Join(directory, anchor.ID+".json"), append(encoded, '\n')); err != nil {
		t.Fatal(err)
	}
}

func completeSyntheticReceipt(index, outcomes int) replicationTransactionRecord {
	objects := []string{syntheticObject(index * 2), syntheticObject(index*2 + 1)}
	return replicationTransactionRecord{
		Version: replicationTransactionRecordVersion, ID: fmt.Sprintf("txn-%d", index), Remote: "hub", State: "complete",
		Outcomes:        syntheticReceiptOutcomes(outcomes),
		PendingObjects:  &objects,
		AcceptedObjects: &objects,
	}
}

// One validated receipt with its anchor, among many completed receipts that
// carry large outcome lists.
func writeSyntheticJournal(t testing.TB, gitDir string, completed, outcomes int) (pendingID string, pendingObjects []string) {
	t.Helper()
	for index := 0; index < completed; index++ {
		writeSyntheticReceipt(t, gitDir, completeSyntheticReceipt(index, outcomes))
	}
	pendingObjects = []string{syntheticObject(900001), syntheticObject(900002)}
	validated := replicationTransactionRecord{
		Version: replicationTransactionRecordVersion, ID: "txn-pending", Remote: "hub", State: "validated",
		Outcomes: syntheticReceiptOutcomes(3), PendingObjects: &pendingObjects, AcceptedObjects: &[]string{},
	}
	writeSyntheticReceipt(t, gitDir, validated)
	writeSyntheticAnchor(t, gitDir, replicationPendingAnchor{Version: replicationPendingAnchorVersion, ID: "txn-pending", Remote: "hub", PendingObjects: &pendingObjects})
	return "txn-pending", pendingObjects
}

func TestReplicationAcceptanceStateFromJournalWithManyOutcomes(t *testing.T) {
	gitDir := t.TempDir()
	pendingID, pendingObjects := writeSyntheticJournal(t, gitDir, 6, 40)
	denied, pending, err := loadReplicationAcceptanceState(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(denied) != len(pendingObjects) || !denied[pendingObjects[0]] || !denied[pendingObjects[1]] {
		t.Fatalf("denied objects = %v, want exactly %v", denied, pendingObjects)
	}
	record, ok := pending[pendingID]
	if len(pending) != 1 || !ok || record.Remote != "hub" || record.State != "validated" || record.PendingObjects == nil || len(*record.PendingObjects) != 2 {
		t.Fatalf("pending = %+v, want only the validated receipt %s", pending, pendingID)
	}
	settled, err := loadSettledReplicationAcceptance(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 6; index++ {
		if !settled[syntheticObject(index*2)] || !settled[syntheticObject(index*2+1)] {
			t.Fatalf("receipt %d objects are not settled: %v", index, settled)
		}
	}
	if settled[pendingObjects[0]] {
		t.Fatalf("a validated receipt's object is settled: %v", settled)
	}
}

func TestReplicationJournalStillFailsClosedOnAMalformedOutcome(t *testing.T) {
	for name, outcomes := range map[string]string{
		"unknown field":     `[{"kind":"actor","id":"a","status":"promoted","measurements":{},"surprise":1}]`,
		"wrong field type":  `[{"kind":"actor","id":7,"status":"promoted","measurements":{}}]`,
		"not a list":        `{"kind":"actor"}`,
		"truncated list":    `[{"kind":"actor","id":"a","status":"promoted","measurements":{}},`,
		"measurement shape": `[{"kind":"actor","id":"a","status":"promoted","measurements":{"Events":"many"}}]`,
	} {
		t.Run(name, func(t *testing.T) {
			gitDir := t.TempDir()
			objects := `["` + syntheticObject(1) + `"]`
			receipt := `{"version":2,"id":"txn-bad","remote":"hub","state":"complete","outcomes":` + outcomes +
				`,"pendingObjects":` + objects + `,"acceptedObjects":` + objects + `}`
			writeSyntheticReceiptBytes(t, gitDir, "txn-bad", []byte(receipt))
			if _, _, err := loadReplicationAcceptanceState(gitDir); err == nil {
				t.Fatal("a receipt with a malformed outcome was accepted")
			}
		})
	}
}

func TestReplicationJournalAcceptsReceiptsWithoutOutcomeValues(t *testing.T) {
	for name, outcomes := range map[string]string{"empty": `[]`, "null": `null`} {
		t.Run(name, func(t *testing.T) {
			gitDir := t.TempDir()
			objects := `["` + syntheticObject(1) + `"]`
			receipt := `{"version":2,"id":"txn-ok","remote":"hub","state":"complete","outcomes":` + outcomes +
				`,"pendingObjects":` + objects + `,"acceptedObjects":` + objects + `}`
			writeSyntheticReceiptBytes(t, gitDir, "txn-ok", []byte(receipt))
			denied, pending, err := loadReplicationAcceptanceState(gitDir)
			if err != nil || len(denied) != 0 || len(pending) != 0 {
				t.Fatalf("denied=%v pending=%v err=%v", denied, pending, err)
			}
		})
	}
}

func heapObjectBytes() uint64 {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}

// Reading the acceptance state of a journal with 100,000 recorded outcomes
// (about 30 MB of receipts) must neither keep them nor build them up while it
// reads. Before the receipts were read without their outcomes, the same read
// held every outcome as a ReplicationOutcome: about 44 MB retained after it
// returned and a 60 MB peak on this journal. A live clone with 4.7 million
// outcomes took 2 to 4 GB.
func TestReplicationAcceptanceStateReadDoesNotHoldReceiptOutcomes(t *testing.T) {
	if testing.Short() {
		t.Skip("writes about 30 MB of receipts")
	}
	gitDir := t.TempDir()
	writeSyntheticJournal(t, gitDir, 40, 2500)
	previous := debug.SetGCPercent(25)
	defer debug.SetGCPercent(previous)
	runtime.GC()
	base := heapObjectBytes()

	var mutex sync.Mutex
	var peak uint64
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(500 * time.Microsecond):
				{
					current := heapObjectBytes()
					mutex.Lock()
					peak = max(peak, current)
					mutex.Unlock()
				}
			}
		}
	}()
	denied, pending, err := loadReplicationAcceptanceState(gitDir)
	records, journalErr := loadReplicationTransactionRecords(gitDir)
	close(stop)
	<-stopped
	if err != nil || journalErr != nil {
		t.Fatalf("read journal: %v / %v", err, journalErr)
	}
	runtime.GC()
	retained := heapObjectBytes()
	runtime.KeepAlive(denied)
	runtime.KeepAlive(pending)
	runtime.KeepAlive(records)
	if len(records) != 41 {
		t.Fatalf("records = %d, want 41", len(records))
	}
	const megabyte = 1 << 20
	mutex.Lock()
	defer mutex.Unlock()
	t.Logf("heap before %d KB, retained %d KB, peak %d KB", base>>10, retained>>10, peak>>10)
	if retained > base+8*megabyte {
		t.Fatalf("journal read holds %d MB after it returns (100,000 outcomes in receipts)", (retained-base)/megabyte)
	}
	if peak > base+40*megabyte {
		t.Fatalf("journal read peaked %d MB above the heap before it (100,000 outcomes in receipts)", (peak-base)/megabyte)
	}
}
