//go:build bettboxd && linux

package main

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func openRootAppPidfd(pid int) (int, error) {
	return unix.PidfdOpen(pid, 0)
}

func sendRootAppPidfdSignal(pidfd int, signal syscall.Signal) error {
	return unix.PidfdSendSignal(pidfd, unix.Signal(signal), nil, 0)
}

func closeRootAppPidfd(pidfd int) error {
	return unix.Close(pidfd)
}
