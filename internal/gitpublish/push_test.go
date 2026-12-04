package gitpublish

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAtomicPublicationBeyondWindowsArgumentLimit(t *testing.T) {
	repo, remote := filepath.Join(t.TempDir(), strings.Repeat("long-path-", 5)), filepath.Join(t.TempDir(), strings.Repeat("remote-path-", 5), "remote.git")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "core.longpaths=true"}, args...)...)
		cmd.Dir = repo
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("git %q: %v %s", args, e, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "--quiet", "--initial-branch=main")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@hn.invalid", "commit", "--allow-empty", "-qm", "Initial")
	run("init", "--bare", "--quiet", remote)
	run("--git-dir="+remote, "config", "core.longpaths", "true")
	run("remote", "add", "origin", remote)
	before := run("for-each-ref", "--format=%(refname) %(objectname)")
	head := run("rev-parse", "HEAD")
	refs := map[string]string{}
	for i := range 400 {
		refs[fmt.Sprintf("refs/hn/proposals/%064x", i)] = head
	}
	refs[fmt.Sprintf("refs/hn/memory/%064x/%064x", 1, 2)] = head
	if e := Push(repo, "origin", refs); e != nil {
		t.Fatal(e)
	}
	advertised := run("ls-remote", "--refs", "origin")
	if len(strings.Split(advertised, "\n")) != 401 || strings.Contains(advertised, "publication-snapshots") {
		t.Fatal("incorrect destination advertisement")
	}
	if after := run("for-each-ref", "--format=%(refname) %(objectname)"); after != before {
		t.Fatal("temporary publication refs survived")
	}
	run("--git-dir="+remote, "config", "receive.advertiseAtomic", "false")
	refs[fmt.Sprintf("refs/hn/actors/%064x", 1)] = head
	if e := Push(repo, "origin", refs); e == nil {
		t.Fatal("unsupported atomic transport used a fallback")
	}
	if after := run("ls-remote", "--refs", "origin"); after != advertised {
		t.Fatal("refused publication changed advertisement")
	}
	if after := run("for-each-ref", "--format=%(refname) %(objectname)"); after != before {
		t.Fatal("failed publication retained temporary refs")
	}
}
