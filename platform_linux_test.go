package main

import (
	"net"
	"os"
	"syscall"
)

func enableBroadcast(c *net.UDPConn) error {
	raw, e := c.SyscallConn()
	if e != nil {
		return e
	}
	var se error
	e = raw.Control(func(fd uintptr) { se = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1) })
	if e != nil {
		return e
	}
	return se
}

func unsupportedEntry(st os.FileInfo) bool { return st.Mode()&os.ModeSymlink != 0 }
