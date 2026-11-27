//go:build !unix

package redis

import "net"

func isIdleConnDead(_ net.Conn, _ bool) bool {
	return false
}
