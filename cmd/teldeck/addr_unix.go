//go:build !windows

package main

import (
	"errors"
	"syscall"
)

func isAddrNotAvail(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL)
}
