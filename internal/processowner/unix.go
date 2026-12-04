//go:build !windows

package processowner

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

type Group struct{ command *exec.Cmd }

func Prepare(cmd *exec.Cmd) (*Group, error) {
	g := &Group{cmd}
	attrs := syscall.SysProcAttr{}
	if cmd.SysProcAttr != nil {
		attrs = *cmd.SysProcAttr
	}
	attrs.Setpgid = true
	cmd.SysProcAttr = &attrs
	// A plain exec.Command has no context watcher and must keep Cancel nil.
	if cmd.Cancel != nil {
		cmd.Cancel = g.Cancel
	}
	return g, nil
}
func (g *Group) Start() error { return g.command.Start() }
func (g *Group) Run() error {
	if e := g.Start(); e != nil {
		return e
	}
	return g.command.Wait()
}
func (g *Group) Cancel() error {
	if g.command.Process == nil {
		return os.ErrProcessDone
	}
	e := syscall.Kill(-g.command.Process.Pid, syscall.SIGKILL)
	if e == syscall.ESRCH {
		return os.ErrProcessDone
	}
	return e
}
func (g *Group) Terminate(grace time.Duration) {
	if g.command.Process == nil {
		return
	}
	_ = syscall.Kill(-g.command.Process.Pid, syscall.SIGTERM)
	end := time.Now().Add(grace)
	for syscall.Kill(-g.command.Process.Pid, 0) == nil && time.Now().Before(end) {
		time.Sleep(10 * time.Millisecond)
	}
	_ = g.Cancel()
}
func (g *Group) Close() { _ = g.Cancel() }
