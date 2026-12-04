package hostfs

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWindowsPrivateACLAndPersistentLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if e := Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if !PrivatePath(dir, 0700) {
		t.Fatal("new private directory ACL refused")
	}
	path := filepath.Join(dir, "lock")
	fd, e := Open(path, syscall.O_CREAT|syscall.O_RDWR|O_NOFOLLOW, 0600)
	if e != nil {
		t.Fatal(e)
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	if !PrivateFile(f, 0600) {
		t.Fatal("new private file ACL refused")
	}
	if e = Flock(fd, LOCK_EX|LOCK_NB); e != nil {
		t.Fatal(e)
	}
	second, e := Open(path, syscall.O_RDWR|O_NOFOLLOW, 0)
	if e != nil {
		t.Fatal(e)
	}
	other := os.NewFile(uintptr(second), path)
	defer other.Close()
	if e = Flock(second, LOCK_EX|LOCK_NB); !errors.Is(e, syscall.EWOULDBLOCK) {
		t.Fatalf("concurrent owner allowed: %v", e)
	}
	if _, e = other.WriteAt([]byte("metadata remains observable"), 0); e != nil {
		t.Fatal("lock incorrectly blocks metadata", e)
	}
	if e = Flock(fd, LOCK_UN); e != nil {
		t.Fatal(e)
	}
	if e = Flock(second, LOCK_EX|LOCK_NB); e != nil {
		t.Fatal("lock not released", e)
	}
	if e = other.Close(); e != nil {
		t.Fatal(e)
	}
	// Everyone access must be rejected, even when POSIX mode emulation says writable.
	out, e := exec.Command("icacls", path, "/grant", "*S-1-1-0:F").CombinedOutput()
	if e != nil {
		t.Fatalf("ACL fixture %v: %s", e, out)
	}
	if PrivatePath(path, 0600) {
		t.Fatal("world-readable key accepted")
	}
}
func TestWindowsRootRefusesInternalSymlink(t *testing.T) {
	dir, e := MkdirTemp("", "hn-root-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	if e = os.WriteFile(filepath.Join(dir, "target"), []byte("secret"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(filepath.Join(dir, "target"), filepath.Join(dir, "link")); e != nil {
		t.Skip("symlink privilege unavailable", e)
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if f, e := RootOpenFile(root, "link", os.O_RDONLY|O_NOFOLLOW, 0); e == nil {
		f.Close()
		t.Fatal("internal symlink followed")
	}
}

func TestWindowsRefusesPrivateStateOnFAT(t *testing.T) {
	root := os.Getenv("HN_TEST_FAT_DIRECTORY")
	if root == "" {
		t.Skip("requires an explicitly supplied disposable FAT volume")
	}
	path := filepath.Join(root, "hn-private-must-refuse")
	if e := Mkdir(path, 0700); e == nil {
		_ = os.Remove(path)
		t.Fatal("private directory created without enforceable ACLs")
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("failed private creation retained an unsafe directory", e)
	}
}

func TestWindowsRootRefusesJunction(t *testing.T) {
	dir, e := MkdirTemp("", "hn-junction-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "target")
	if e = Mkdir(target, 0700); e != nil {
		t.Fatal(e)
	}
	if e = WriteFile(filepath.Join(target, "secret"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(dir, "link")
	out, e := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput()
	if e != nil {
		t.Fatalf("junction fixture: %v %s", e, out)
	}
	if PrivatePath(link, 0700) {
		t.Fatal("junction treated as private directory")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	if f, e := RootOpenFile(root, "link/secret", os.O_RDONLY|O_NOFOLLOW, 0); e == nil {
		f.Close()
		t.Fatal("internal junction followed")
	}
}

func TestWindowsPrivateFilesDoNotInheritBroadParentAccess(t *testing.T) {
	parent := t.TempDir()
	out, e := exec.Command("icacls", parent, "/grant", "*S-1-1-0:(OI)(CI)F").CombinedOutput()
	if e != nil {
		t.Fatalf("ACL fixture: %v %s", e, out)
	}
	// Positive control proves the inherited Everyone permission is observable.
	plain, e := os.CreateTemp(parent, "plain-")
	if e != nil {
		t.Fatal(e)
	}
	if PrivateFile(plain, 0600) {
		plain.Close()
		t.Fatal("ACL detector missed broad inherited access")
	}
	plain.Close()
	private, e := CreateTemp(parent, "private-")
	if e != nil {
		t.Fatal(e)
	}
	if !PrivateFile(private, 0600) {
		private.Close()
		t.Fatal("private temporary file inherited Everyone access")
	}
	private.Close()
	path := filepath.Join(parent, "private-write")
	if e = WriteFile(path, []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if !PrivatePath(path, 0600) {
		t.Fatal("private write inherited Everyone access")
	}
	unsafePath := filepath.Join(parent, "existing")
	if e = os.WriteFile(unsafePath, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = WriteFile(unsafePath, []byte("replace"), 0600); e == nil {
		t.Fatal("write adopted insecure existing file")
	}
	data, e := os.ReadFile(unsafePath)
	if e != nil || string(data) != "untouched" {
		t.Fatal("refused write truncated insecure existing file", e)
	}
}
