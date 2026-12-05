//go:build bettboxd && !(linux || darwin)

package main

import "os"

// Only used for the host test executable; Android enforces Unix ownership
// and a per-data-directory flock in addition to the loopback listener.
func rootPrivate(os.FileInfo) bool           { return true }
func rootProcessLock(string) (func(), error) { return func() {}, nil }
func rootBootTrusted(os.FileInfo) bool       { return true }
