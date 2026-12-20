package main

import (
	"fmt"
	"runtime"
	"testing"
)

// An agent clone that has synced for weeks repeats the same accepted objects in
// thousands of receipts: 3,951 receipts named 5.8 million accepted object IDs,
// only 138,401 of them distinct, and decoding gave each one its own string
// (about 350 MB of a 1.1 GB sync). Loading the journal keeps one copy per
// distinct object ID.
func TestReplicationJournalKeepsOneCopyOfARepeatedObjectID(t *testing.T) {
	gitDir := t.TempDir()
	const receipts, objects = 300, 2000
	shared := make([]string, objects)
	for index := range shared {
		shared[index] = syntheticObject(index)
	}
	for index := 0; index < receipts; index++ {
		accepted := append([]string(nil), shared...)
		pending := []string{syntheticObject(objects + index)}
		writeSyntheticReceipt(t, gitDir, replicationTransactionRecord{
			Version: replicationTransactionRecordVersion, ID: fmt.Sprintf("txn-%d", index), Remote: "hub", State: "complete",
			PendingObjects: &pending, AcceptedObjects: &accepted,
		})
	}
	shared = nil
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	records, err := loadReplicationTransactionRecords(gitDir)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	retained := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	if len(records) != receipts {
		t.Fatalf("loaded %d receipts, want %d", len(records), receipts)
	}
	for _, record := range records {
		if record.AcceptedObjects == nil || len(*record.AcceptedObjects) != objects || (*record.AcceptedObjects)[17] != syntheticObject(17) {
			t.Fatalf("receipt %s lost its accepted objects", record.ID)
		}
	}
	// 600,000 object IDs: about 29 MB as separate strings, plus 9.6 MB of
	// slice headers that stay either way.
	const limit = 16 << 20
	if retained > limit {
		t.Fatalf("the journal retained %d MB for %d accepted object IDs of which %d are distinct, want under %d MB",
			retained>>20, receipts*objects, objects, limit>>20)
	}
	runtime.KeepAlive(records)
}
