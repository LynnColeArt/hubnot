package main

import (
	"bytes"
	"testing"
)

// Readers refuse a run log over maxRunLogSize, so the writer must keep the
// truncation notice inside that limit.
func TestTruncatedRunLogStaysWithinTheReaderLimit(t *testing.T) {
	log := &cappedLog{limit: maxRunLogSize}
	if _, err := log.Write(bytes.Repeat([]byte("x"), maxRunLogSize+1)); err != nil {
		t.Fatal(err)
	}
	got := log.Bytes()
	if len(got) > maxRunLogSize {
		t.Fatalf("truncated log is %d bytes, readers accept %d", len(got), maxRunLogSize)
	}
	if !bytes.HasSuffix(got, []byte("\n[log truncated by Hubnot]\n")) {
		t.Fatal("truncated log lost its notice")
	}
}
