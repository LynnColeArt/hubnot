//go:build !windows

package hostfs

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestPrivateDescriptorsCloseOnExec(t *testing.T) {
	fd, e := Open(filepath.Join(t.TempDir(), "private.lock"), syscall.O_CREAT|syscall.O_RDWR|O_NOFOLLOW, 0600)
	if e != nil {
		t.Fatal(e)
	}
	file := os.NewFile(uintptr(fd), "private lock")
	defer file.Close()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
	if errno != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Fatalf("private descriptor may reach child processes: flags=%d error=%v", flags, errno)
	}
}
