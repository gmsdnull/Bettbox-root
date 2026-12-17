//go:build bettboxd && !linux

package main

import (
	"errors"
	"syscall"
)

func openRootAppPidfd(pid int) (int, error) {
	return -1, errors.New("pidfd signaling is only supported on Linux")
}

func sendRootAppPidfdSignal(pidfd int, signal syscall.Signal) error {
	return errors.New("pidfd signaling is only supported on Linux")
}

func closeRootAppPidfd(pidfd int) error {
	return nil
}
