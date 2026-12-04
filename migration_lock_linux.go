package main

import (
	"hubnot/internal/hostfs"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const migrationLockFormat = "hn.migration-lock/1\n"

// Keep the inode after unlocking. Unlinking a flock file permits a third
// process to lock a different inode while another waiter owns the original.
// Kernel ownership ends on process exit, including SIGKILL; PID reuse is irrelevant.
func migrationLock(dir string) (func(), error) {
	if e := migrationPrivateDir(dir); e != nil {
		return nil, e
	}
	path := filepath.Join(dir, "apply.lock")
	flags := syscall.O_RDWR | hostfs.O_NOFOLLOW | hostfs.O_NONBLOCK | syscall.O_CLOEXEC
	fd, e := hostfs.Open(path, flags|syscall.O_CREAT|syscall.O_EXCL, 0600)
	fresh := e == nil
	if os.IsExist(e) {
		fd, e = hostfs.Open(path, flags, 0)
	}
	failure := func(code, message string) (func(), error) { return nil, consumerFailure(code, message) }
	if e != nil {
		return failure("recovery_required", "Migration lock ownership cannot be verified.")
	}
	file := os.NewFile(uintptr(fd), "migration lock")
	fail := func(code, message string) (func(), error) { file.Close(); return failure(code, message) }
	info, e := file.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return fail("recovery_required", "Migration lock ownership cannot be verified.")
	}
	if e = hostfs.Flock(fd, hostfs.LOCK_EX|hostfs.LOCK_NB); e != nil {
		if e == syscall.EWOULDBLOCK || e == syscall.EAGAIN {
			return fail("migration_busy", "Another process owns this migration session.")
		}
		return fail("recovery_required", "Migration lock ownership cannot be verified.")
	}
	if fresh {
		if _, e = file.WriteString(migrationLockFormat); e == nil {
			e = file.Sync()
		}
	} else {
		var raw []byte
		raw, e = io.ReadAll(io.LimitReader(file, int64(len(migrationLockFormat)+1)))
		if e == nil && string(raw) != migrationLockFormat {
			return fail("recovery_required", "Legacy or ambiguous migration lock requires operator recovery; ownership was not taken.")
		}
	}
	if e != nil {
		return fail("recovery_required", "Migration lock ownership cannot be verified.")
	}
	return func() { _ = file.Close() }, nil
}
