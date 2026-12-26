// The MIT License (MIT)
//
// Copyright (c) 2015 xtaci
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package kcp

import (
	"net"
	"sync"
	"testing"
	"time"
)

// stuckPacketConn is a connection whose reads and writes block until it is closed.
type stuckPacketConn struct {
	recordingPacketConn
	writing chan struct{} // receives a value when a write begins
	closed  chan struct{}
	once    sync.Once
}

func newStuckPacketConn() *stuckPacketConn {
	return &stuckPacketConn{writing: make(chan struct{}, 1), closed: make(chan struct{})}
}

func (c *stuckPacketConn) ReadFrom([]byte) (int, net.Addr, error) {
	<-c.closed
	return 0, nil, net.ErrClosed
}

func (c *stuckPacketConn) WriteTo([]byte, net.Addr) (int, error) {
	select {
	case c.writing <- struct{}{}:
	default:
	}
	<-c.closed
	return 0, net.ErrClosed
}

func (c *stuckPacketConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *stuckPacketConn) waitForWrite(t *testing.T) {
	t.Helper()
	select {
	case <-c.writing:
	case <-time.After(5 * time.Second):
		t.Fatal("the session does not write, although its connection is not busy")
	}
}

// TestBlockedWritesHoldUpNoOthers verifies that sessions whose connections block do
// not keep other sessions from sending.
func TestBlockedWritesHoldUpNoOthers(t *testing.T) {
	raddr, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer raddr.Close()

	// More than there are shared workers. Each one must get as far as its write.
	for i := range 20 {
		conn := newStuckPacketConn()
		s, err := NewConn4(uint32(i), raddr.LocalAddr(), nil, 0, 0, false, conn)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		defer conn.Close() // first, because Close waits for the write
		if _, err := s.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		conn.waitForWrite(t)
	}

	// A session with a UDP socket still sends.
	s, err := DialWithOptions(raddr.LocalAddr().String(), nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	raddr.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := raddr.ReadFrom(make([]byte, maxPacketSize)); err != nil {
		t.Fatalf("a session with a UDP socket does not send: %v", err)
	}
}

// TestWrappedUDPConnSendsAlone verifies that a type around a UDP socket does not count
// as one, because its own methods may block.
func TestWrappedUDPConnSendsAlone(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var pc net.PacketConn = conn
		if wrapped {
			pc = struct{ *net.UDPConn }{conn}
		}
		s, err := NewConn2(conn.LocalAddr(), nil, 0, 0, pc)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if alone := s.sender.alone != nil; alone != wrapped {
			t.Errorf("wrapped: %v, sends alone: %v", wrapped, alone)
		}
	}
}

// TestCloseEndsBlockedWrite verifies that Close does not wait forever for a write to a
// connection that the session owns.
func TestCloseEndsBlockedWrite(t *testing.T) {
	conn := newStuckPacketConn()
	defer conn.Close()
	s, err := NewConn4(1, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, nil, 0, 0, true, conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	conn.waitForWrite(t)

	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close waits for a write that only closing the connection can end")
	}
}
