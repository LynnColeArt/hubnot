// Package gitpublish publishes pinned native facts without platform-sized argv.
package gitpublish

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
)

func git(repository, input string, args ...string) error {
	// Git for Windows otherwise applies its legacy MAX_PATH limit to the
	// temporary refs, even when Go and the underlying filesystem accept them.
	if runtime.GOOS == "windows" {
		args = append([]string{"-c", "core.longpaths=true"}, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = repository
	cmd.Stdin = strings.NewReader(input)
	if output, e := cmd.CombinedOutput(); e != nil {
		return fmt.Errorf("Git publication failed: %w: %s", e, output)
	}
	return nil
}

// Push keeps the remote name, transport configuration and hooks of ordinary Git
// push. Private, non-authoritative local snapshots permit three short wildcard
// refspecs rather than exceeding Windows' command-line limit on larger projects.
// Destination updates are one atomic transaction. No sequential fallback exists.
func Push(repository, remote string, refs map[string]string) (err error) {
	if len(refs) == 0 {
		return nil
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	prefix := "refs/hn/publication-snapshots/" + hex.EncodeToString(nonce[:]) + "/"
	names := make([]string, 0, len(refs))
	for ref := range refs {
		names = append(names, ref)
	}
	sort.Strings(names)
	families := map[string]bool{}
	var create, remove strings.Builder
	create.WriteString("start\n")
	remove.WriteString("start\n")
	for _, ref := range names {
		family := ""
		for _, candidate := range []string{"actors", "proposals", "memory"} {
			if strings.HasPrefix(ref, "refs/hn/"+candidate+"/") {
				family = candidate
				break
			}
		}
		oid := refs[ref]
		_, decodeError := hex.DecodeString(oid)
		if family == "" || strings.ContainsAny(ref, " \t\r\n\x00:\\?*[") || strings.Contains(ref, "..") || (len(oid) != 40 && len(oid) != 64) || decodeError != nil {
			return errors.New("invalid native publication snapshot")
		}
		snapshot := prefix + strings.TrimPrefix(ref, "refs/hn/")
		fmt.Fprintf(&create, "create %s %s\n", snapshot, oid)
		fmt.Fprintf(&remove, "delete %s %s\n", snapshot, oid)
		families[family] = true
	}
	create.WriteString("prepare\ncommit\n")
	remove.WriteString("prepare\ncommit\n")
	if err = git(repository, create.String(), "update-ref", "--stdin"); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, git(repository, remove.String(), "update-ref", "--stdin")) }()
	args := []string{"push", "--atomic", "--", remote}
	for _, family := range []string{"actors", "proposals", "memory"} {
		if families[family] {
			args = append(args, prefix+family+"/*:refs/hn/"+family+"/*")
		}
	}
	return git(repository, "", args...)
}
