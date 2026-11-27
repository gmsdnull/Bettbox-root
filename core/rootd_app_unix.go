//go:build bettboxd && (linux || darwin)

package main

import (
	"os/exec"
	"os/signal"
	"syscall"
)

func rootAppDetach(command *exec.Cmd) { command.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func rootAppIgnoreHangup()            { signal.Ignore(syscall.SIGHUP) }
