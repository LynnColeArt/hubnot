package main

import (
	"os"
	"strings"
	"testing"
)

// Git's fsck refuses a pack whose tree names a .gitattributes or .gitmodules
// blob it does not carry. A repository with those files at the root and in a
// tree on the policy path must still authorize an audit rule, and the pack
// must carry exactly those blobs.
func TestAuditAuthorizeCarriesGitattributesAndGitmodulesOnThePath(t *testing.T) {
	_, id, at := auditFixture(t)
	files := map[string]string{
		".gitattributes":               "*.bin binary\n",
		".gitmodules":                  "",
		".hn/.gitattributes":           "*.json text\n",
		".hn/pipelines/.gitattributes": "*.json -diff\n",
	}
	for name, content := range files {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, "add", name)
	}
	mustGit(t, "commit", "-qm", "attributes and modules")
	at = mustGitText(t, "rev-parse", "HEAD")
	auth := auditAuthorizeFixture(t, id, at)
	objects, err := auditPackObjectIDs(auth.Attachments["audit.pack"], len(at))
	if err != nil {
		t.Fatal(err)
	}
	carried := map[string]bool{}
	for _, object := range objects {
		carried[object] = true
	}
	for name := range files {
		blob := mustGitText(t, "rev-parse", at+":"+name)
		if !carried[blob] {
			t.Fatalf("audit pack does not carry %s (%s)", name, blob)
		}
	}
	if _, err := AuditRequest(at, "check", "", id); err != nil {
		t.Fatalf("audit request after authorization: %v", err)
	}
}

// A pack signed before those blobs were carried holds the same closure without
// them. Its signature cannot be redone, so it must stay valid.
func TestAuditPackBindingAcceptsPacksWithoutAttributeBlobs(t *testing.T) {
	_, id, _ := auditFixture(t)
	if err := os.WriteFile(".gitattributes", []byte("*.bin binary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "add", ".gitattributes")
	mustGit(t, "commit", "-qm", "attributes")
	at := mustGitText(t, "rev-parse", "HEAD")
	auth := auditAuthorizeFixture(t, id, at)
	pack := func(withMeta bool, drop string) []byte {
		t.Helper()
		objects, err := auditDependencyObjectIDsAt("", auth.Event, withMeta)
		if err != nil {
			t.Fatal(err)
		}
		kept := []string{}
		for _, object := range objects {
			if object != drop {
				kept = append(kept, object)
			}
		}
		raw, err := gitInput([]byte(strings.Join(kept, "\n")+"\n"), nil, "pack-objects", "--stdout", "--window=0", "--depth=0")
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if err := validateAuditPackBinding("", auth.Event, pack(false, "")); err != nil {
		t.Fatalf("pack without the attribute blob: %v", err)
	}
	policy := mustGitText(t, "rev-parse", at+":.hn/policy.json")
	for _, withMeta := range []bool{true, false} {
		if err := validateAuditPackBinding("", auth.Event, pack(withMeta, policy)); err == nil {
			t.Fatalf("pack without the policy blob accepted, withMeta=%t", withMeta)
		}
	}
}
