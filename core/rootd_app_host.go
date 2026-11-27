//go:build bettboxd && !(linux || darwin)

package main

import "os/exec"

// App runtime commands reject non-Android hosts before spawning any process.
func rootAppDetach(command *exec.Cmd) {}
func rootAppIgnoreHangup()            {}
