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
	"bytes"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/transport/v5/deadline"
)

// A consumer can read a session through SetReadNotify and TryRead alone.
func TestTryReadWithNotify(t *testing.T) {
	port := nextPort()
	l := echoServer(port, nil)
	defer l.Close()
	sess, err := dialEcho(port, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	ready := make(chan struct{}, 1)
	sess.SetReadNotify(func() {
		select {
		case ready <- struct{}{}:
		default:
		}
	})

	want := bytes.Repeat([]byte("0123456789abcdef"), 4096)
	writeDone := make(chan error, 1)
	go func() {
		_, err := sess.Write(want)
		writeDone <- err
	}()

	var got []byte
	buf := make([]byte, 1500)
	deadline := time.After(10 * time.Second)
	for len(got) < len(want) {
		n, err := sess.TryRead(buf)
		if err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			got = append(got, buf[:n]...)
			continue
		}
		select {
		case <-ready:
		case <-deadline:
			t.Fatalf("got %d of %d bytes", len(got), len(want))
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatal("echo mismatch")
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	// Either the close itself or the closed socket's read error.
	if _, err := sess.TryRead(buf); err == nil {
		t.Fatalf("TryRead after Close: %v", err)
	}
}

type readNotifyPacketConn struct{ recordingPacketConn }

func (*readNotifyPacketConn) SetPacketReceiver(func([]byte, net.Addr, error)) {}

func TestCloseCallsReadNotify(t *testing.T) {
	s, err := NewConn3(1, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}, nil, 0, 0, &readNotifyPacketConn{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var calls atomic.Int32
	s.SetReadNotify(func() { calls.Add(1) })
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("Close invoked read notification %d times, want 1", got)
	}
}

func TestConcurrentReadersNotifiedForBufferedData(t *testing.T) {
	s := &UDPSession{
		shutdown:     make(chan struct{}),
		readEvent:    make(chan struct{}, 1),
		readErrorCh:  make(chan struct{}),
		readDeadline: deadline.New(),
		kcp:          NewKCP(1, nil),
	}
	s.input.Reset([]byte("ab"))
	defer close(s.shutdown)

	type result struct {
		value byte
		err   error
	}
	results := make(chan result, 1)
	go func() {
		select {
		case <-s.readEvent:
			var b [1]byte
			_, err := s.Read(b[:])
			results <- result{value: b[0], err: err}
		case <-s.shutdown:
		}
	}()

	var first [1]byte
	if n, err := s.Read(first[:]); n != 1 || err != nil || first[0] != 'a' {
		t.Fatalf("first read = (%d, %v, %q), want (1, nil, 'a')", n, err, first[0])
	}
	select {
	case r := <-results:
		if r.err != nil || r.value != 'b' {
			t.Fatalf("second read = (%q, %v), want ('b', nil)", r.value, r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("remaining buffered data did not notify the reader")
	}
}

func TestSetReadNotifyNilRemovesCallback(t *testing.T) {
	var s UDPSession
	calls := 0
	s.SetReadNotify(func() { calls++ })
	s.callReadNotify()
	s.SetReadNotify(nil)
	s.callReadNotify()
	if calls != 1 {
		t.Fatalf("callback ran %d times, want 1", calls)
	}
}
