//go:build windows

package engine

import (
	"context"
	"net"
	"syscall"
)

// listenUDPReuse 绑定 UDP 端口；reuse=true 时开 SO_REUSEADDR（组播多进程共享端口需要）。
func listenUDPReuse(laddr *net.UDPAddr, reuse bool) (*net.UDPConn, error) {
	lc := net.ListenConfig{}
	if reuse {
		lc.Control = func(network, address string, c syscall.RawConn) error {
			var soErr error
			err := c.Control(func(fd uintptr) {
				soErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			})
			if err != nil {
				return err
			}
			return soErr
		}
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", laddr.String())
	if err != nil {
		return nil, err
	}
	uc, ok := pc.(*net.UDPConn)
	if !ok {
		pc.Close()
		return nil, syscall.EAFNOSUPPORT
	}
	return uc, nil
}
