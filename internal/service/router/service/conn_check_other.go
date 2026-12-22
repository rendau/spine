//go:build !unix

package service

import "net"

func isIdleTCPConnDead(_ net.Conn) bool {
	return false
}
