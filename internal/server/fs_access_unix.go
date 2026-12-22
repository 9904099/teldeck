//go:build !windows

package server

import "golang.org/x/sys/unix"

func canReadTraverseDir(path string) bool {
	return unix.Access(path, unix.R_OK|unix.X_OK) == nil
}

func checkWriteTraverseDir(path string) error {
	return unix.Access(path, unix.W_OK|unix.X_OK)
}

func canWriteTraverseDir(path string) bool {
	return checkWriteTraverseDir(path) == nil
}
