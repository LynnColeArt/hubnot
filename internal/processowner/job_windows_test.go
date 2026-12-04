package processowner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsJobClosesOnOwnerExit(t *testing.T) {
	mode := os.Getenv("HN_TEST_JOB_DEATH")
	if mode == "child" {
		if e := os.WriteFile(os.Getenv("HN_TEST_JOB_READY"), []byte("ready"), 0600); e != nil {
			os.Exit(18)
		}
		time.Sleep(1500 * time.Millisecond)
		if e := os.WriteFile(os.Getenv("HN_TEST_JOB_EFFECT"), []byte("escaped"), 0600); e != nil {
			os.Exit(19)
		}
		return
	}
	if mode == "parent" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsJobClosesOnOwnerExit$")
		cmd.Env = append(os.Environ(), "HN_TEST_JOB_DEATH=child")
		owner, e := Prepare(cmd)
		if e != nil {
			os.Exit(20)
		}
		if e = owner.Start(); e != nil {
			os.Exit(21)
		}
		end := time.Now().Add(5 * time.Second)
		for {
			if _, e = os.Stat(os.Getenv("HN_TEST_JOB_READY")); e == nil {
				break
			}
			if time.Now().After(end) {
				owner.Close()
				os.Exit(22)
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(23) // Deliberately bypass every deferred cleanup and Close call.
	}
	root := t.TempDir()
	ready, effect := filepath.Join(root, "ready"), filepath.Join(root, "effect")
	parent := exec.Command(os.Args[0], "-test.run=^TestWindowsJobClosesOnOwnerExit$")
	parent.Env = append(os.Environ(), "HN_TEST_JOB_DEATH=parent", "HN_TEST_JOB_READY="+ready, "HN_TEST_JOB_EFFECT="+effect)
	out, e := parent.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("owner %v %s", e, out)
	}
	time.Sleep(2 * time.Second)
	if _, e = os.Stat(effect); !os.IsNotExist(e) {
		t.Fatal("job descendant survived owner process exit", e)
	}
}
