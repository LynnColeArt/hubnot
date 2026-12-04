package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"hubnot/internal/migration"
)

type interruptedMigrationDestination struct {
	migrationReceiptDestination
	directory string
}

func (d *interruptedMigrationDestination) Apply(ctx context.Context, in migration.Intent, ac migration.ApplyContext) (migration.Receipt, error) {
	receipt, err := d.migrationReceiptDestination.Apply(ctx, in, ac)
	f, e := os.OpenFile(filepath.Join(d.directory, "effects"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return receipt, e
	}
	if _, e = f.WriteString(in.ID + "\n"); e == nil {
		e = f.Sync()
	}
	f.Close()
	if e != nil {
		return receipt, e
	}
	if in.ID == "comment" {
		raw, _ := json.Marshal(struct {
			Receipt migration.Receipt
			Payload string
		}{d.commentReceipt, d.commentPayload})
		if e = os.WriteFile(filepath.Join(d.directory, "destination-receipt"), raw, 0600); e != nil {
			return receipt, e
		}
		// Simulate abrupt death after a durable remote effect, before the engine can
		// record its receipt or release the session lock. No deferred cleanup runs.
		os.Exit(23)
	}
	return receipt, err
}
func TestMigrationInterruptedProcessRecovery(t *testing.T) {
	ctx := context.Background()
	if dir := os.Getenv("HN_TEST_INTERRUPTED_SESSION"); dir != "" {
		s, e := OpenMigrationSession(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		d := &interruptedMigrationDestination{migrationReceiptDestination: migrationReceiptDestination{locator: s.Plan.Destination}, directory: dir}
		if e = ApplyMigration(ctx, s, d, "operator"); e != nil {
			t.Fatal(e)
		}
		t.Fatal("expected abrupt exit")
	}
	snapshot, blobs := migrationForeignSnapshot()
	d := &migrationReceiptDestination{locator: migration.Locator{Kind: "fixture", Repository: "destination"}}
	s, e := PrepareMigration(ctx, filepath.Join(t.TempDir(), "session"), snapshot, blobs, migration.Selection{Destination: d.locator}, d, migration.DefaultLimits(), nil)
	if e != nil {
		t.Fatal(e)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestMigrationInterruptedProcessRecovery$")
	child.Env = append(os.Environ(), "HN_TEST_INTERRUPTED_SESSION="+s.Directory, "TMPDIR="+t.TempDir())
	out, e := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("child %v %s", e, out)
	}
	effectsPath := filepath.Join(s.Directory, "effects")
	before, e := os.ReadFile(effectsPath)
	if e != nil || string(before) != "issue\ncomment\n" {
		t.Fatalf("durable effects %q %v", before, e)
	}
	s, e = OpenMigrationSession(ctx, s.Directory)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(s.Directory, "destination-receipt"))
	if e != nil {
		t.Fatal(e)
	}
	var saved struct {
		Receipt migration.Receipt
		Payload string
	}
	if e = json.Unmarshal(raw, &saved); e != nil {
		t.Fatal(e)
	}
	d.exact = true
	d.commentReceipt = saved.Receipt
	d.commentPayload = saved.Payload
	for range 2 {
		if e = ApplyMigration(ctx, s, d, "operator"); e != nil {
			t.Fatal(e)
		}
	}
	after, _ := os.ReadFile(effectsPath)
	if string(after) != string(before) || d.creates != 0 || d.comments != 0 {
		t.Fatal("resume duplicated an external effect")
	}
	// Lock release never bypasses authenticated checkpoint validation.
	progress := filepath.Join(s.Directory, "progress.json")
	if e = os.WriteFile(progress, []byte(`{}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e = ApplyMigration(ctx, s, d, "operator"); e == nil {
		t.Fatal("tampered progress accepted")
	}
}

func TestMigrationRecoveryLocksFailClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	unlock, e := migrationLock(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = migrationLock(dir); e == nil || !strings.HasPrefix(e.Error(), "migration_busy:") {
		t.Fatalf("live owner %v", e)
	}
	unlock()
	unlock, e = migrationLock(dir)
	if e != nil {
		t.Fatal("released owner not recoverable", e)
	}
	unlock()
	for _, value := range []string{"", "legacy PID 1", "hn.migration-lock/2\n"} {
		if e = os.WriteFile(filepath.Join(dir, "apply.lock"), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e = migrationLock(dir); e == nil || !strings.HasPrefix(e.Error(), "recovery_required:") || strings.Contains(e.Error(), dir) {
			t.Fatalf("ambiguous lock %v", e)
		}
	}
}

type interruptedLocalMigrationDestination struct{ LocalMigrationDestination }

func (d interruptedLocalMigrationDestination) Apply(ctx context.Context, in migration.Intent, ac migration.ApplyContext) (migration.Receipt, error) {
	receipt, e := d.LocalMigrationDestination.Apply(ctx, in, ac)
	if e == nil {
		os.Exit(23)
	}
	return receipt, e
}

func TestMigrationInterruptedNativeRefRecovery(t *testing.T) {
	ctx := context.Background()
	if dir := os.Getenv("HN_TEST_INTERRUPTED_NATIVE_SESSION"); dir != "" {
		session, e := OpenMigrationSession(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		d := interruptedLocalMigrationDestination{LocalMigrationDestination{session.Plan.Destination.Repository}}
		if e = ApplyMigration(ctx, session, d, "operator"); e != nil {
			t.Fatal(e)
		}
		t.Fatal("expected abrupt exit after real native promotion")
	}
	source := inReplicationTestRepository(t)
	signer := testIdentity(t, "Native recovery source")
	event := newEvent(signer, "issue.open", 1, "")
	event.Title = "Exact signed native recovery"
	signed, e := appendEvent(event, signer)
	if e != nil {
		t.Fatal(e)
	}
	snapshot, e := ExportProjectSnapshot(ctx, filepath.Join(source, ".git"), []string{"refs/heads/main", actorRef(signer.Actor)}, migration.DefaultLimits())
	if e != nil {
		t.Fatal(e)
	}
	defer snapshot.Close()
	for _, divergent := range []bool{false, true} {
		name := "exact"
		if divergent {
			name = "divergent"
		}
		t.Run(name, func(t *testing.T) {
			destination := migrationBare(t)
			d := LocalMigrationDestination{destination}
			session, e := PrepareMigration(ctx, filepath.Join(t.TempDir(), "session"), snapshot.Snapshot, snapshot, migration.Selection{Destination: d.Locator()}, d, migration.DefaultLimits(), []migration.Decision{{FindingID: "local/governance", Action: "preserve", Mapping: json.RawMessage(`{}`)}})
			if e != nil {
				t.Fatal(e)
			}
			child := exec.Command(os.Args[0], "-test.run=^TestMigrationInterruptedNativeRefRecovery$")
			child.Env = append(os.Environ(), "HN_TEST_INTERRUPTED_NATIVE_SESSION="+session.Directory, "TMPDIR="+t.TempDir())
			output, e := child.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 23 {
				t.Fatalf("child %v %s", e, output)
			}
			for _, native := range snapshot.Snapshot.NativeRefs {
				ref, e := migrationObservationRef(snapshot.Snapshot.SourceID, native)
				if e != nil {
					t.Fatal(e)
				}
				actual, e := migrationReadRef(ctx, destination, ref)
				if e != nil || actual != native.OID {
					t.Fatal("durable native promotion missing", ref, actual, e)
				}
				if native.Kind == "actor" && actual != signed.Commit {
					t.Fatal("signed actor bytes changed")
				}
			}
			if divergent {
				ref, _ := migrationObservationRef(snapshot.Snapshot.SourceID, snapshot.Snapshot.NativeRefs[0])
				wrong, e := projectGit(ctx, destination, []byte("divergent destination"), 256, "hash-object", "-w", "--stdin")
				if e != nil {
					t.Fatal(e)
				}
				if _, e = projectGit(ctx, destination, nil, 256, "update-ref", ref, strings.TrimSpace(string(wrong))); e != nil {
					t.Fatal(e)
				}
			}
			before, e := projectGit(ctx, destination, nil, 1<<20, "for-each-ref", "--format=%(refname) %(objectname)")
			if e != nil {
				t.Fatal(e)
			}
			if _, e = OpenMigrationSession(ctx, session.Directory); e != nil {
				t.Fatal(e)
			}
			e = ApplyMigration(ctx, session, d, "operator")
			if divergent && e == nil {
				t.Fatal("divergent native state silently overwritten")
			}
			if !divergent && e != nil {
				t.Fatal(e)
			}
			if !divergent {
				if e = ApplyMigration(ctx, session, d, "operator"); e != nil {
					t.Fatal("completed native retry", e)
				}
			}
			after, e := projectGit(ctx, destination, nil, 1<<20, "for-each-ref", "--format=%(refname) %(objectname)")
			if e != nil || string(after) != string(before) {
				t.Fatal("resume changed durable destination refs", e)
			}
		})
	}
}
