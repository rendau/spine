//go:build unix

package service

import (
	"errors"
	"net"
	"syscall"
)

// isIdleTCPConnDead неблокирующе проверяет через MSG_PEEK, не закрыл ли уже апстрим
// простаивающее keep-alive соединение (FIN -> n==0, RST -> ошибка != EAGAIN),
// до того как транспорт начнёт писать туда новый HTTP/1.1 запрос.
func isIdleTCPConnDead(conn net.Conn) bool {
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return false
	}
	rawConn, err := sc.SyscallConn()
	if err != nil {
		return false
	}
	var dead bool
	if ctlErr := rawConn.Control(func(fd uintptr) {
		var buf [1]byte
		n, _, recvErr := syscall.Recvfrom(int(fd), buf[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		if recvErr == nil {
			dead = n >= 0
			return
		}
		if errors.Is(recvErr, syscall.EAGAIN) || errors.Is(recvErr, syscall.EWOULDBLOCK) || errors.Is(recvErr, syscall.EINTR) {
			dead = false
			return
		}
		dead = true
	}); ctlErr != nil {
		return false
	}
	return dead
}
