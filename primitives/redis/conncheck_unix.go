//go:build unix

package redis

import (
	"crypto/tls"
	"net"
	"syscall"
)

// isIdleConnDead performs a zero-allocation, non-blocking kernel socket peek (MSG_PEEK|MSG_DONTWAIT)
// on an idle connection before reuse so server-closed (FIN / RST / TLS close_notify) idle sockets
// are evicted cleanly prior to writing non-idempotent commands.
func isIdleConnDead(conn net.Conn, allowServerPush bool) bool {
	isTLS := false
	raw := conn
	if cc, ok := raw.(*countingConn); ok {
		raw = cc.Conn
	}
	if tc, ok := raw.(*tls.Conn); ok {
		isTLS = true
		raw = tc.NetConn()
	}
	sc, ok := raw.(syscall.Conn)
	if !ok {
		return false
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return true
	}

	dead := false
	var buf [1]byte
	rerr := rc.Read(func(fd uintptr) bool {
		n, _, recvErr := syscall.Recvfrom(int(fd), buf[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		if recvErr == syscall.EAGAIN || recvErr == syscall.EWOULDBLOCK || recvErr == syscall.EINTR {
			// Socket is open with zero unexpected bytes waiting.
			return true
		}
		if recvErr != nil {
			dead = true
			return true
		}
		if n == 0 {
			// Peer sent TCP FIN (EOF) while connection was idle.
			dead = true
			return true
		}
		if isTLS && !allowServerPush {
			// Unexpected TLS record (such as close_notify alert) arrived while idle.
			dead = true
		}
		return true
	})
	if rerr != nil {
		return true
	}
	return dead
}
