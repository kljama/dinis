package server

import (
	"context"
	"net"
	"syscall"
	"testing"
)

// With a larger buffer, DINIS disconnects a slow client that reads (see connSendBuffer).
func TestLimitSendBuffer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	size := func() (n int) {
		raw, err := conn.(*net.TCPConn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		if err := raw.Control(func(fd uintptr) {
			n, err = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF)
		}); err != nil {
			t.Fatal(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := size()
	LimitSendBuffer(context.Background(), conn)
	if got := size(); got == before || got > 2*connSendBuffer {
		t.Errorf("send buffer: %d bytes, before %d, expected a maximum of %d", got, before, 2*connSendBuffer)
	}
}
