//go:build !windows

package main

import (
	"io"
	"os"
	"sync"
	"syscall"
)

func openFrameStdin() (io.ReadCloser, error) {
	// Inherited stdin may be a blocking descriptor. Closing that original
	// os.File does not necessarily unblock a kernel read. Give the runtime poller
	// an owned nonblocking duplicate so cancellation can close and join its read.
	connection, err := os.Stdin.SyscallConn()
	if err != nil {
		return nil, frameInputError("repository_error", "cannot open frame input")
	}
	fd, stdinFD := -1, -1
	var duplicateError error
	if err = connection.Control(func(raw uintptr) { stdinFD = int(raw); fd, duplicateError = syscall.Dup(stdinFD) }); err != nil || duplicateError != nil {
		return nil, frameInputError("repository_error", "cannot open frame input")
	}

	syscall.CloseOnExec(fd)
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFL, 0)
	if errno != 0 {
		_ = syscall.Close(fd)
		return nil, frameInputError("repository_error", "cannot open frame input")
	}
	if err = syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd)
		return nil, frameInputError("repository_error", "cannot open frame input")
	}
	return &frameStdin{File: os.NewFile(uintptr(fd), "frame input"), inheritedFD: stdinFD, nonblocking: flags&syscall.O_NONBLOCK != 0}, nil
}

type frameStdin struct {
	*os.File
	inheritedFD int
	nonblocking bool
	once        sync.Once
	closeError  error
}

func (input *frameStdin) Close() error {
	input.once.Do(func() {
		input.closeError = input.File.Close()
		if err := syscall.SetNonblock(input.inheritedFD, input.nonblocking); input.closeError == nil {
			input.closeError = err
		}
	})
	return input.closeError
}
