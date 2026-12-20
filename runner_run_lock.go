package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"hubnot/internal/hostfs"
)

// runLockPollInterval paces the wait for a measured run to release the run lock.
const runLockPollInterval = 100 * time.Millisecond

// takeRunLock waits for the exclusive lock on path, the lock a measured run on
// this machine holds. The wait polls without blocking in the kernel so that
// cancelling ctx (SIGINT or SIGTERM for runner watch) ends it. The caller must
// call the returned release once the request's result is recorded locally, so
// the publish that follows does not hold the machine.
func takeRunLock(ctx context.Context, path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open run lock %s: %w", path, err)
	}
	for hostfs.Flock(int(file.Fd()), hostfs.LOCK_EX|hostfs.LOCK_NB) != nil {
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, fmt.Errorf("wait for run lock %s: %w", path, ctx.Err())
		case <-time.After(runLockPollInterval):
		}
	}
	return func() {
		_ = hostfs.Flock(int(file.Fd()), hostfs.LOCK_UN)
		_ = file.Close()
	}, nil
}

// runnerHoldHeld reports whether another process holds the exclusive lock on
// path, probing without waiting. A missing file is free. Any other flock
// failure counts as held, so a runner never starts beside a measured run it
// cannot rule out.
func runnerHoldHeld(path string) (bool, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("probe hold file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if err := hostfs.Flock(int(file.Fd()), hostfs.LOCK_EX|hostfs.LOCK_NB); err != nil {
		return true, nil
	}
	_ = hostfs.Flock(int(file.Fd()), hostfs.LOCK_UN)
	return false, nil
}

// executeRunRequestUnderRunLock executes an accepted request while holding the
// run lock, and returns held without executing when --run-hold finds a
// measured run in progress. The lock is released before this returns, so the
// caller's publish never runs under it.
func executeRunRequestUnderRunLock(ctx context.Context, events []StoredEvent, request *StoredEvent, identity *Identity, options runnerOptions) (*StoredEvent, bool, error) {
	if options.RunLock == "" {
		stored, err := executeRunRequest(ctx, events, request, identity, options.Backend, false)
		return stored, false, err
	}
	release, err := takeRunLock(ctx, options.RunLock)
	if err != nil {
		return nil, false, err
	}
	defer release()
	if options.RunHold != "" {
		busy, err := runnerHoldHeld(options.RunHold)
		if err != nil {
			return nil, false, err
		}
		if busy {
			return nil, true, nil
		}
	}
	stored, err := executeRunRequest(ctx, events, request, identity, options.Backend, false)
	return stored, false, err
}
