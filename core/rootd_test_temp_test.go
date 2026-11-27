package main

import (
	"os"
	"testing"
	"time"
)

// Windows directory notifications can release their handles just after Close
// returns. Retry cleanup for a bounded interval; persistent leaks still fail.
func rootTestTempDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	t.Cleanup(func() {
		var err error
		for attempt := 0; attempt < 40; attempt++ {
			err = os.RemoveAll(directory)
			if err == nil {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Errorf("temporary Root state did not close cleanly: %v", err)
	})
	return directory
}
