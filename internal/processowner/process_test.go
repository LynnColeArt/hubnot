package processowner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestOwnedProcessRunsAndCancellationJoins(t *testing.T) {
	if os.Getenv("HN_TEST_PROCESS_HELPER") == "true" {
		for {
			time.Sleep(time.Second)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnedProcessRunsAndCancellationJoins$")
	cmd.Env = append(os.Environ(), "HN_TEST_PROCESS_HELPER=true")
	owner, e := Prepare(cmd)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	start := time.Now()
	e = owner.Run()
	if e == nil || ctx.Err() == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("cancelled process not joined: %v, %v", e, ctx.Err())
	}
}

func TestOwnedProcessStopsDescendants(t *testing.T) {
	mode := os.Getenv("HN_TEST_DESCENDANT_MODE")
	if mode == "child" {
		time.Sleep(1500 * time.Millisecond)
		if e := os.WriteFile(os.Getenv("HN_TEST_DESCENDANT_EFFECT"), []byte("escaped"), 0600); e != nil {
			os.Exit(17)
		}
		return
	}
	if mode == "parent" {
		child := exec.Command(os.Args[0], "-test.run=^TestOwnedProcessStopsDescendants$")
		child.Env = append(os.Environ(), "HN_TEST_DESCENDANT_MODE=child")
		if e := child.Start(); e != nil {
			os.Exit(18)
		}
		if e := os.WriteFile(os.Getenv("HN_TEST_DESCENDANT_READY"), []byte("ready"), 0600); e != nil {
			os.Exit(19)
		}
		for {
			time.Sleep(time.Second)
		}
	}
	root := t.TempDir()
	ready := filepath.Join(root, "ready")
	effect := filepath.Join(root, "effect")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnedProcessStopsDescendants$")
	cmd.Env = append(os.Environ(), "HN_TEST_DESCENDANT_MODE=parent", "HN_TEST_DESCENDANT_READY="+ready, "HN_TEST_DESCENDANT_EFFECT="+effect)
	owner, e := Prepare(cmd)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	if e = owner.Start(); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, e = os.Stat(ready); e == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			_ = cmd.Wait()
			t.Fatal("helper never spawned descendant")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if e = cmd.Wait(); e == nil {
		t.Fatal("cancelled owner exited successfully")
	}
	owner.Close()
	time.Sleep(2 * time.Second)
	if _, e = os.Stat(effect); !os.IsNotExist(e) {
		t.Fatal("descendant survived owner cancellation", e)
	}
}

func TestOwnedProcessCancellationDuringStart(t *testing.T) {
	for _, delay := range []time.Duration{0, time.Millisecond, 10 * time.Millisecond} {
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnedProcessRunsAndCancellationJoins$")
		cmd.Env = append(os.Environ(), "HN_TEST_PROCESS_HELPER=true")
		owner, e := Prepare(cmd)
		if e != nil {
			cancel()
			t.Fatal(e)
		}
		done := make(chan error, 1)
		go func() { done <- owner.Run() }()
		time.Sleep(delay)
		cancel()
		select {
		case e = <-done:
			owner.Close()
			if e == nil {
				t.Fatal("cancelled start succeeded")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("process start and cancellation deadlocked")
		}
	}
}
