//go:build windows

package main

import (
	"errors"
	"syscall"
)

// wsaeaddrnotavail (10049) is Winsock's WSAEADDRNOTAVAIL.
const wsaeaddrnotavail = syscall.Errno(10049)

func isAddrNotAvail(err error) bool {
	return errors.Is(err, wsaeaddrnotavail)
}
