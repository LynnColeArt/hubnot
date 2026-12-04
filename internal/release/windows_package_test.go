package release_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hubnot/internal/release"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPackageWindowsZIPReproducible(t *testing.T) {
	repo, rev := fixture(t)
	root := t.TempDir()
	options := release.Options{Repository: repo, Revision: rev, Version: "1.2.3", Targets: []string{"windows/amd64"}, Variants: []string{"standard", "native-only"}}
	for _, name := range []string{"first", "second"} {
		options.Output = filepath.Join(root, name)
		if e := release.Package(context.Background(), options); e != nil {
			t.Fatal(e)
		}
	}
	for _, variant := range []string{"", "_native-only"} {
		name := "hubnot_1.2.3_windows_amd64" + variant + ".zip"
		first, e := os.ReadFile(filepath.Join(root, "first", name))
		if e != nil {
			t.Fatal(e)
		}
		second, e := os.ReadFile(filepath.Join(root, "second", name))
		if e != nil || !bytes.Equal(first, second) {
			t.Fatal("ZIP not reproducible", e)
		}
		reader, e := zip.NewReader(bytes.NewReader(first), int64(len(first)))
		if e != nil {
			t.Fatal(e)
		}
		var executable []byte
		var build release.BuildProvenance
		seen := map[string]bool{}
		for _, file := range reader.File {
			if seen[file.Name] || !file.Mode().IsRegular() {
				t.Fatal("unsafe ZIP member", file.Name)
			}
			seen[file.Name] = true
			input, e := file.Open()
			if e != nil {
				t.Fatal(e)
			}
			data, e := io.ReadAll(input)
			input.Close()
			if e != nil {
				t.Fatal(e)
			}
			switch filepath.Base(file.Name) {
			case "hn.exe":
				executable = data
			case "BUILD.json":
				if e = json.Unmarshal(data, &build); e != nil {
					t.Fatal(e)
				}
			}
		}
		digest := sha256.Sum256(executable)
		if len(executable) < 2 || string(executable[:2]) != "MZ" || build.Target != "windows/amd64" || build.ExecutableSHA256 != hex.EncodeToString(digest[:]) {
			t.Fatal("ZIP executable/provenance mismatch", build)
		}
	}
}
