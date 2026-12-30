package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A repository may track a symlink, and git archive emits it as a tar symlink
// entry. Extracting the run commit must restore the link with its stored
// target instead of refusing the whole gate as an unsupported entry.
func TestExtractCommitRestoresTrackedSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires developer mode on Windows")
	}
	inReplicationTestRepository(t)
	if err := os.MkdirAll("data", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("data", "file.txt"), []byte("payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("deep", 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"link-to-data":     "data",
		"content":          "nowhere/missing",
		"deep/nested-link": "../data",
	}
	for name, target := range links {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	mustGit(t, "add", "-A")
	mustGit(t, "commit", "-q", "-m", "symlinks")
	commit := mustGitText(t, "rev-parse", "HEAD")

	root, err := extractCommit(commit)
	if err != nil {
		t.Fatalf("a tracked symlink failed extraction: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	for name, target := range links {
		got, err := os.Readlink(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("%s was not restored as a link: %v", name, err)
		}
		if got != target {
			t.Fatalf("%s -> %q, want %q", name, got, target)
		}
	}
	content, err := os.ReadFile(filepath.Join(root, "data", "file.txt"))
	if err != nil || string(content) != "payload\n" {
		t.Fatalf("regular file beside the links = %q, %v", content, err)
	}
}

// An archive entry must never be written through a symlink an earlier entry
// created: that would let a committed link redirect extraction outside the
// run directory.
func TestRunArchiveRefusesWritesThroughExtractedSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires developer mode on Windows")
	}
	outside := t.TempDir()
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	entries := []struct {
		header tar.Header
		body   string
	}{
		{tar.Header{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777}, ""},
		{tar.Header{Name: "escape/planted", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len("owned"))}, "owned"},
	}
	for _, entry := range entries {
		header := entry.header
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	root, err := extractArchive(buffer.Bytes())
	if err == nil {
		_ = os.RemoveAll(root)
		t.Fatal("an entry written through an extracted symlink was accepted")
	}
	if _, statErr := os.Lstat(filepath.Join(outside, "planted")); !os.IsNotExist(statErr) {
		t.Fatalf("the entry escaped the run directory into %s: stat error %v", outside, statErr)
	}
}
