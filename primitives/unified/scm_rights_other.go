//go:build !unix

package unified

import (
	"net"
	"os"
)

// SendListenersUnix returns ErrInvalidConfig on non-Unix platforms that do not support SCM_RIGHTS.
func SendListenersUnix(_ *net.UnixConn, _, _ *os.File) error {
	return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "Unix SCM_RIGHTS FD passing is only supported on Unix platforms"}
}

// RecvListenersUnix returns ErrInvalidConfig on non-Unix platforms that do not support SCM_RIGHTS.
func RecvListenersUnix(_ *net.UnixConn) (*os.File, *os.File, error) {
	return nil, nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "Unix SCM_RIGHTS FD passing is only supported on Unix platforms"}
}

func dupSocketFileNonblockPlatform(_ any, _ string) (*os.File, bool, error) {
	return nil, false, nil
}

func ensureNonblockFilePlatform(_ *os.File) {}

func isOwnedDirectoryPlatform(_ string) bool {
	return false
}
