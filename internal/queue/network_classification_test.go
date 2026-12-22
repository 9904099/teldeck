package queue

import (
	"net"
	"os"
	"syscall"
	"testing"
)

func TestNetworkClassificationRejectsFilesystemAndDialPermission(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "open", Path: "fixture.part", Err: syscall.EACCES},
		&os.PathError{Op: "write", Path: "fixture.part", Err: syscall.ENOSPC},
		&net.OpError{Op: "dial", Net: "tcp", Err: syscall.EACCES},
	} {
		if IsNetworkError(err) {
			t.Errorf("permanent local failure classified as network: %T %v", err, err)
		}
	}
}
