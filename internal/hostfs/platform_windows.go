package hostfs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	O_NOFOLLOW = 1 << 28
	O_NONBLOCK = 1 << 29
	LOCK_EX    = 2
	LOCK_NB    = 4
	LOCK_UN    = 8
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var security = syscall.NewLazyDLL("advapi32.dll")
var lockFile = kernel.NewProc("LockFileEx")
var unlockFile = kernel.NewProc("UnlockFileEx")
var getSecurity = security.NewProc("GetSecurityInfo")
var getAce = security.NewProc("GetAce")
var convertSD = security.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
var localFree = kernel.NewProc("LocalFree")

func currentSID() (string, error) {
	t, e := syscall.OpenCurrentProcessToken()
	if e != nil {
		return "", e
	}
	defer t.Close()
	u, e := t.GetTokenUser()
	if e != nil {
		return "", e
	}
	return u.User.Sid.String()
}
func privateSecurity(directory bool) (*syscall.SecurityAttributes, func(), error) {
	sid, e := currentSID()
	if e != nil {
		return nil, nil, e
	}
	inherit := ""
	if directory {
		inherit = "OICI"
	}
	text, e := syscall.UTF16PtrFromString("O:" + sid + "D:P(A;" + inherit + ";FA;;;" + sid + ")(A;" + inherit + ";FA;;;SY)(A;" + inherit + ";FA;;;BA)")
	if e != nil {
		return nil, nil, e
	}
	var descriptor uintptr
	ok, _, e := convertSD.Call(uintptr(unsafe.Pointer(text)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	if ok == 0 {
		return nil, nil, e
	}
	return &syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: descriptor}, func() { localFree.Call(descriptor) }, nil
}
func Open(path string, flags int, mode uint32) (int, error) {
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return -1, e
	}
	access := uint32(syscall.GENERIC_READ | 0x20000)
	if flags&syscall.O_RDWR != 0 {
		access |= syscall.GENERIC_WRITE
	} else if flags&syscall.O_WRONLY != 0 {
		access = syscall.GENERIC_WRITE | 0x20000
	}
	creation := uint32(syscall.OPEN_EXISTING)
	if flags&syscall.O_CREAT != 0 {
		creation = syscall.OPEN_ALWAYS
		if flags&syscall.O_EXCL != 0 {
			creation = syscall.CREATE_NEW
		}
	}
	attrs := uint32(syscall.FILE_ATTRIBUTE_NORMAL | 0x00200000)
	var sa *syscall.SecurityAttributes
	var free func()
	if flags&syscall.O_CREAT != 0 && mode&0077 == 0 {
		sa, free, e = privateSecurity(false)
		if e != nil {
			return -1, e
		}
		defer free()
	}
	h, e := syscall.CreateFile(p, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, sa, creation, attrs, 0)
	if e != nil {
		return -1, e
	}
	var info syscall.ByHandleFileInformation
	e = syscall.GetFileInformationByHandle(h, &info)
	if e != nil || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		syscall.CloseHandle(h)
		return -1, syscall.EINVAL
	}
	kind, e := syscall.GetFileType(h)
	if e != nil || kind != syscall.FILE_TYPE_DISK {
		syscall.CloseHandle(h)
		return -1, syscall.EINVAL
	}
	if mode != 0 && mode&0077 == 0 && !privateHandle(h) {
		syscall.CloseHandle(h)
		return -1, syscall.EACCES
	}
	if flags&syscall.O_TRUNC != 0 {
		if e = syscall.Ftruncate(h, 0); e != nil {
			syscall.CloseHandle(h)
			return -1, e
		}
	}

	return int(h), nil
}
func Flock(fd, flags int) error {
	// Reserve a byte beyond all application metadata. Unlike flock, Windows
	// byte locks also prohibit reads, so locking offset zero would break observers.
	ov := syscall.Overlapped{Offset: 0xffffffff, OffsetHigh: 0x7fffffff}
	var ok uintptr
	var e error
	if flags&LOCK_UN != 0 {
		ok, _, e = unlockFile.Call(uintptr(fd), 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
	} else {
		var options uintptr
		if flags&LOCK_EX != 0 {
			options |= 2
		}
		if flags&LOCK_NB != 0 {
			options |= 1
		}
		ok, _, e = lockFile.Call(uintptr(fd), options, 0, 1, 0, uintptr(unsafe.Pointer(&ov)))
	}
	runtime.KeepAlive(&ov)
	if ok != 0 {
		return nil
	}
	if errors.Is(e, syscall.Errno(33)) {
		return syscall.EWOULDBLOCK
	}
	return e
}
func PrivateFile(f *os.File, _ os.FileMode) bool { return privateHandle(syscall.Handle(f.Fd())) }
func PrivatePath(path string, _ os.FileMode) bool {
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return false
	}
	h, e := syscall.CreateFile(p, 0x20000, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, 0x02000000|0x00200000, 0)
	if e != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var info syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(h, &info) == nil && info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0 && privateHandle(h)
}
func privateHandle(h syscall.Handle) bool {
	sid, e := currentSID()
	if e != nil {
		return false
	}
	var owner *syscall.SID
	var acl, descriptor unsafe.Pointer
	code, _, _ := getSecurity.Call(uintptr(h), 1, 1|4, uintptr(unsafe.Pointer(&owner)), 0, uintptr(unsafe.Pointer(&acl)), 0, uintptr(unsafe.Pointer(&descriptor)))
	if code != 0 || descriptor == nil {
		return false
	}
	defer localFree.Call(uintptr(descriptor))
	if acl == nil || owner == nil {
		return false
	}
	ownerText, e := owner.String()
	if e != nil || (ownerText != sid && ownerText != "S-1-5-18" && ownerText != "S-1-5-32-544") {
		return false
	}
	type aclHeader struct {
		Revision, Reserved     byte
		Size, Count, Reserved2 uint16
	}
	head := (*aclHeader)(acl)
	if head.Count == 0 {
		return false
	}
	own := false
	for i := uint16(0); i < head.Count; i++ {
		var ace unsafe.Pointer
		ok, _, _ := getAce.Call(uintptr(acl), uintptr(i), uintptr(unsafe.Pointer(&ace)))
		if ok == 0 || ace == nil {
			return false
		}
		kind := *(*byte)(ace)
		flags := *(*byte)(unsafe.Add(ace, 1))
		size := *(*uint16)(unsafe.Add(ace, 2))
		if flags&8 != 0 {
			continue
		} // INHERIT_ONLY_ACE does not grant access to this object.
		if kind == 1 {
			continue
		} // Denials never broaden access.
		if kind != 0 || size < 16 {
			return false
		}
		trustee, e := (*syscall.SID)(unsafe.Add(ace, 8)).String()
		if e != nil {
			return false
		}
		if trustee != sid && trustee != "S-1-5-18" && trustee != "S-1-5-32-544" {
			return false
		}
		if trustee == sid {
			own = true
		}
	}
	return own
}
func Symlink(oldname, newname string) error { return os.Symlink(oldname, newname) }
func Mkdir(path string, mode os.FileMode) error {
	if mode&0077 != 0 {
		return os.Mkdir(path, mode)
	}
	p, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	sa, free, e := privateSecurity(true)
	if e != nil {
		return e
	}
	defer free()
	if e = syscall.CreateDirectory(p, sa); e != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: e}
	}
	if !PrivatePath(path, mode) {
		_ = os.Remove(path)
		return syscall.EACCES
	}

	return nil
}
func MkdirAll(path string, mode os.FileMode) error {
	if info, e := os.Lstat(path); e == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return syscall.ENOTDIR
		}
		if mode&0077 == 0 && !PrivatePath(path, mode) {
			return syscall.EACCES
		}
		return nil
	}
	parent := filepath.Dir(path)
	if parent != path {
		if e := MkdirAll(parent, 0755); e != nil {
			return e
		}
	}
	e := Mkdir(path, mode)
	if os.IsExist(e) {
		return MkdirAll(path, mode)
	}
	return e
}

// Windows does not expose a supported fsync for directory handles. Every
// private file is flushed before MoveFileEx publication; no stronger power-loss
// atomicity is claimed for directory entries.
func SyncDirectory(string) error { return nil }

func MkdirTemp(parent, pattern string) (string, error) {
	if strings.ContainsAny(pattern, `/\`) {
		return "", syscall.EINVAL
	}
	if parent == "" {
		parent = os.TempDir()
	}
	prefix, suffix := pattern, ""
	if n := strings.LastIndexByte(pattern, '*'); n >= 0 {
		prefix, suffix = pattern[:n], pattern[n+1:]
	}
	for range 100 {
		var raw [12]byte
		if _, e := rand.Read(raw[:]); e != nil {
			return "", e
		}
		path := filepath.Join(parent, prefix+hex.EncodeToString(raw[:])+suffix)
		e := Mkdir(path, 0700)
		if e == nil {
			return path, nil
		}
		if !os.IsExist(e) {
			return "", e
		}
	}
	return "", syscall.EEXIST
}
func RootOpenFile(root *os.Root, name string, flags int, mode os.FileMode) (*os.File, error) {
	flags &^= O_NOFOLLOW | O_NONBLOCK
	if !filepath.IsLocal(name) {
		return nil, syscall.EINVAL
	}
	components := strings.Split(filepath.ToSlash(name), "/")
	prefix := ""
	for _, part := range components {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, syscall.EINVAL
		}
	}
	if flags&os.O_TRUNC != 0 {
		return nil, syscall.EINVAL
	}
	before, e := root.Lstat(name)
	if e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	if e == nil && (!before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0) {
		return nil, syscall.EINVAL
	}
	if os.IsNotExist(e) && flags&os.O_CREATE != 0 {
		flags |= os.O_EXCL
	}
	f, e := root.OpenFile(name, flags, mode)
	if e != nil {
		return nil, e
	}
	actual, e := f.Stat()
	after, ae := root.Lstat(name)
	if e != nil || ae != nil || !actual.Mode().IsRegular() || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(actual, after) || before != nil && !os.SameFile(before, actual) {
		f.Close()
		return nil, syscall.EINVAL
	}
	return f, nil
}
func PrivateRootPath(root *os.Root, name string, mode os.FileMode) bool {
	f, e := RootOpenFile(root, name, os.O_RDONLY, 0)
	if e != nil {
		return false
	}
	defer f.Close()
	return PrivateFile(f, mode)
}
func Executable(f *os.File, _ os.FileInfo) bool {
	var header [2]byte
	n, e := f.ReadAt(header[:], 0)
	return e == nil && n == 2 && string(header[:]) == "MZ" && strings.EqualFold(filepath.Ext(f.Name()), ".exe")
}

func CreateTemp(parent, pattern string) (*os.File, error) {
	if strings.ContainsAny(pattern, `/\`) {
		return nil, syscall.EINVAL
	}
	if parent == "" {
		parent = os.TempDir()
	}
	prefix, suffix := pattern, ""
	if n := strings.LastIndexByte(pattern, '*'); n >= 0 {
		prefix, suffix = pattern[:n], pattern[n+1:]
	}
	for range 100 {
		var raw [12]byte
		if _, e := rand.Read(raw[:]); e != nil {
			return nil, e
		}
		name := filepath.Join(parent, prefix+hex.EncodeToString(raw[:])+suffix)
		f, e := OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e == nil {
			return f, nil
		}
		if !os.IsExist(e) {
			return nil, e
		}
	}
	return nil, syscall.EEXIST
}
func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	if mode&0077 != 0 {
		return os.OpenFile(path, flags, mode)
	}
	if flags&os.O_APPEND != 0 {
		return nil, syscall.EINVAL
	}
	fd, e := Open(path, flags|O_NOFOLLOW, uint32(mode))
	if e != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: e}
	}
	return os.NewFile(uintptr(fd), path), nil
}
func WriteFile(path string, data []byte, mode os.FileMode) error {
	if mode&0077 != 0 {
		return os.WriteFile(path, data, mode)
	}
	f, e := OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	_, e = f.Write(data)
	closeError := f.Close()
	if e != nil {
		return e
	}
	return closeError
}
