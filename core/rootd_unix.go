//go:build bettboxd && (linux || darwin)

package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func rootPrivate(st os.FileInfo) bool {
	return st.Mode().Perm()&0077 == 0 && int(st.Sys().(*syscall.Stat_t).Uid) == os.Geteuid()
}

func rootProcessLock(path string) (func(), error) {
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return func() { _ = unix.Close(fd) }, nil
}

// Shared startup directories may be readable, but never writable by other users.
func rootBootTrusted(st os.FileInfo) bool {
	return st.Mode().Perm()&0022 == 0 && int(st.Sys().(*syscall.Stat_t).Uid) == os.Geteuid()
}
