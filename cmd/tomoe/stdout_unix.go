package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// stdoutForJSON returns the real stdout and points file descriptor 1 at
// stderr, so that whatever else is printed, by Go or by the native
// libraries, stays out of the JSON.
func stdoutForJSON() (*os.File, error) {
	fd, err := unix.Dup(1)
	if err != nil {
		return nil, err
	}
	if err := unix.Dup2(2, 1); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "stdout"), nil
}
