package processowner

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var createJob = kernel.NewProc("CreateJobObjectW")
var setJob = kernel.NewProc("SetInformationJobObject")
var assignJob = kernel.NewProc("AssignProcessToJobObject")
var terminateJob = kernel.NewProc("TerminateJobObject")
var threadFirst = kernel.NewProc("Thread32First")
var threadNext = kernel.NewProc("Thread32Next")
var openThread = kernel.NewProc("OpenThread")
var resumeThread = kernel.NewProc("ResumeThread")

type Group struct {
	command   *exec.Cmd
	job       syscall.Handle
	mu        sync.Mutex
	cancelled bool
}
type limits struct {
	ProcessTime, JobTime                                       int64
	Flags                                                      uint32
	MinWorkingSet, MaxWorkingSet                               uintptr
	ActiveLimit                                                uint32
	Affinity                                                   uintptr
	Priority, Scheduling                                       uint32
	IO                                                         [6]uint64
	ProcessMemory, JobMemory, PeakProcessMemory, PeakJobMemory uintptr
}

func Prepare(cmd *exec.Cmd) (*Group, error) {
	h, _, e := createJob.Call(0, 0)
	if h == 0 {
		return nil, e
	}
	config := limits{Flags: 0x2000}
	ok, _, e := setJob.Call(h, 9, uintptr(unsafe.Pointer(&config)), unsafe.Sizeof(config))
	if ok == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return nil, e
	}
	g := &Group{command: cmd, job: syscall.Handle(h)}
	attrs := syscall.SysProcAttr{}
	if cmd.SysProcAttr != nil {
		attrs = *cmd.SysProcAttr
	}
	attrs.CreationFlags |= 0x00000004
	cmd.SysProcAttr = &attrs // CREATE_SUSPENDED
	if cmd.Cancel != nil {
		cmd.Cancel = g.Cancel
	}
	return g, nil
}
func (g *Group) Start() error {
	if e := g.command.Start(); e != nil {
		return e
	}
	g.mu.Lock()
	locked := true
	defer func() {
		if locked {
			g.mu.Unlock()
		}
	}()
	fail := func(e error) error {
		locked = false
		g.mu.Unlock()
		_ = g.command.Process.Kill()
		_ = g.command.Wait()
		return e
	}
	if g.cancelled {
		return fail(fmt.Errorf("process start cancelled"))
	}
	h, e := syscall.OpenProcess(0x0101, false, uint32(g.command.Process.Pid))
	if e != nil {
		return fail(e)
	}
	defer syscall.CloseHandle(h)
	ok, _, e := assignJob.Call(uintptr(g.job), uintptr(h))
	if ok == 0 {
		return fail(e)
	}
	// The suspended primary thread cannot execute or create descendants before
	// job assignment. Go closes its thread handle, so reopen the owned initial threads.
	snapshot, e := syscall.CreateToolhelp32Snapshot(4, 0)
	if e != nil {
		return fail(e)
	}
	defer syscall.CloseHandle(snapshot)
	type entry struct {
		Size, Usage, ID, Owner uint32
		Base, Delta            int32
		Flags                  uint32
	}
	t := entry{}
	t.Size = uint32(unsafe.Sizeof(t))
	ok, _, e = threadFirst.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&t)))
	threads := []syscall.Handle{}
	defer func() {
		for _, thread := range threads {
			syscall.CloseHandle(thread)
		}
	}()
	for ok != 0 {
		if t.Owner == uint32(g.command.Process.Pid) {
			thread, _, err := openThread.Call(2, 0, uintptr(t.ID))
			if thread == 0 {
				return fail(err)
			}
			threads = append(threads, syscall.Handle(thread))
		}
		t.Size = uint32(unsafe.Sizeof(t))
		ok, _, e = threadNext.Call(uintptr(snapshot), uintptr(unsafe.Pointer(&t)))
	}
	resumed := false
	for _, thread := range threads {
		count, _, err := resumeThread.Call(uintptr(thread))
		if count == 0xffffffff {
			return fail(err)
		}
		if count > 0 {
			resumed = true
		}
	}
	if resumed {
		return nil
	}

	return fail(fmt.Errorf("owned primary thread unavailable: %w", e))
}
func (g *Group) Run() error {
	if e := g.Start(); e != nil {
		return e
	}
	return g.command.Wait()
}
func (g *Group) Cancel() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cancelled = true
	if g.job == 0 {
		return os.ErrProcessDone
	}
	ok, _, e := terminateJob.Call(uintptr(g.job), 1)
	if ok == 0 {
		return e
	}
	return nil
}
func (g *Group) Terminate(time.Duration) { _ = g.Cancel() }
func (g *Group) Close() {
	_ = g.Cancel()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = syscall.CloseHandle(g.job)
		g.job = 0
	}
}
