//go:build !linux

package main

import (
	"hubnot/internal/hostfs"
	"os"
	"path/filepath"
)

func migrationLock(dir string) (func(), error) {
	if e := migrationPrivateDir(dir); e != nil {
		return nil, e
	}
	p := filepath.Join(dir, "apply.lock")
	f, e := hostfs.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return nil, consumerFailure("recovery_required", "Migration is busy or interrupted; automatic recovery is supported on Linux only.")
	}
	return func() { _ = f.Close(); _ = os.Remove(p) }, nil
}
