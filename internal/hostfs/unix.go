//go:build !windows

package hostfs

import (
	"os"
	"syscall"
)

const (
	O_NOFOLLOW = syscall.O_NOFOLLOW
	O_NONBLOCK = syscall.O_NONBLOCK
	LOCK_EX    = syscall.LOCK_EX
	LOCK_NB    = syscall.LOCK_NB
	LOCK_UN    = syscall.LOCK_UN
)

func Open(path string, flags int, mode uint32) (int, error) {
	return syscall.Open(path, flags|syscall.O_CLOEXEC, mode)
}
func Flock(fd, flags int) error { return syscall.Flock(fd, flags) }
func PrivateFile(f *os.File, mode os.FileMode) bool {
	i, e := f.Stat()
	return e == nil && (mode == 0 && i.Mode().Perm()&0077 == 0 || mode != 0 && i.Mode().Perm() == mode)
}
func PrivatePath(path string, mode os.FileMode) bool {
	i, e := os.Lstat(path)
	return e == nil && i.Mode()&os.ModeSymlink == 0 && (mode == 0 && i.Mode().Perm()&0077 == 0 || mode != 0 && i.Mode().Perm() == mode)
}
func Mkdir(path string, mode os.FileMode) error    { return os.Mkdir(path, mode) }
func MkdirAll(path string, mode os.FileMode) error { return os.MkdirAll(path, mode) }
func Symlink(oldname, newname string) error        { return os.Symlink(oldname, newname) }
func SyncDirectory(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}

func MkdirTemp(parent, pattern string) (string, error) { return os.MkdirTemp(parent, pattern) }
func RootOpenFile(root *os.Root, name string, flags int, mode os.FileMode) (*os.File, error) {
	return root.OpenFile(name, flags, mode)
}
func PrivateRootPath(root *os.Root, name string, mode os.FileMode) bool {
	info, e := root.Lstat(name)
	return e == nil && info.Mode()&os.ModeSymlink == 0 && (mode == 0 && info.Mode().Perm()&0077 == 0 || mode != 0 && info.Mode().Perm() == mode)
}
func Executable(_ *os.File, info os.FileInfo) bool     { return info.Mode().Perm()&0111 != 0 }
func CreateTemp(dir, pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }
func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flags, mode)
}
func WriteFile(path string, data []byte, mode os.FileMode) error {
	return os.WriteFile(path, data, mode)
}
