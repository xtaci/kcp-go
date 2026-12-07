// The MIT License (MIT)
//
// Copyright (c) 2015 xtaci
// Copyright (c) 2026 Coia Prant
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

	"github.com/pkg/errors"
	liberrros "github.com/xtaci/xlib-go/net/errors"
	libnetip "github.com/xtaci/xlib-go/net/netip"
)

func isValidAddr(addr net.Addr) bool {
	switch addr := addr.(type) {
	case nil:
		return false
	case *net.UDPAddr:
		return addr != nil
	default:
		return true
	}
}

// isUnicast rejects unspecified, multicast, and limited broadcast destinations.
func isUnicast(addr libnetip.Addr) bool {
	if addr.IsUnspecified() {
		return false
	}

	if addr.IsMulticast() {
		return false
	}

	if addr == libnetip.IPv4Broadcast() {
		return false
	}

	return true
}

// isSameAddr compares net.Addr.
func isSameAddr(a, b net.Addr) bool {
	if a == nil || b == nil {
		return false
	}

	{
		ua, ok := a.(*net.UDPAddr)
		if !ok {
			goto compareCustom
		}

		ub, ok := b.(*net.UDPAddr)
		if !ok {
			goto compareCustom
		}

		// Fast path for net.UDPAddr, that avoid string allocation.
		return isSameUDPAddr(ua, ub)
	}

compareCustom:
	return a.String() == b.String()
}

// isSameUDPAddr compares UDP addresses, including their IPv6 zones.
func isSameUDPAddr(a, b *net.UDPAddr) bool {
	if a == nil || b == nil {
		return false
	}

	// fast path for same pointer.
	if a == b {
		return true
	}

	if a.Port != b.Port {
		return false
	}

	if !a.IP.Equal(b.IP) {
		return false
	}

	if a.Zone != b.Zone {
		return false
	}

	return true
}

// readLoop chooses one receive loop for the lifetime of the client session.
// Batch and AddrPort paths return false only when unavailable; once a loop
// starts, read errors are reported rather than falling through to another.
func (s *UDPSession) readLoop() {
	if s.readLoopBatch() {
		return
	}

	if s.readLoopGenericUDP() {
		return
	}

	s.readLoopGeneric()
}

// readLoop handles connections without the UDP-specific interface. The batch
// connection may still be available if the connection implements batch I/O.
func (l *Listener) readLoop() {
	if l.readLoopBatch() {
		return
	}

	l.readLoopGeneric()
}

// readLoopUDP handles a UDP listener without destination control messages.
func (l *Listener) readLoopUDP() {
	if l.readLoopBatchUDP() {
		return
	}

	l.readLoopGenericUDP()
}

// readLoopUnspecified handles wildcard listeners that need destination
// control messages to distinguish local addresses and choose reply sources.
func (l *Listener) readLoopUnspecified() {
	if l.readLoopBatchUnspecified() {
		return
	}

	l.readLoopGenericUnspecified()
}

// PacketPusher is a net.PacketConn that can hand each received packet to a
// callback instead of being read. A client session or Listener on such a
// conn runs no read goroutine and processes each packet inside the callback,
// OOB handlers included, so a slow handler delays every conn the pusher
// serves.
//
// The pusher must not call fn concurrently, just as one goroutine reads a
// conn. fn may modify b but must not keep it after returning. A non-nil err
// ends reads. Closing a client session or Listener sets a nil fn, which must
// remove the receiver. Closing a Listener also closes its accepted sessions.
// When err is nil, raddr must be a non-nil net.Addr. Packets with a nil
// source address or a nil *net.UDPAddr are ignored.
//
// SetPacketReceiver is called with internal locks held. Implementations must
// not call back into kcp from inside SetPacketReceiver — no calls into the
// owning Listener or session, and no acquisition of any lock reachable from
// them. Doing so will deadlock.
type PacketPusher interface {
	SetPacketReceiver(fn func(b []byte, raddr net.Addr, err error))
}

// pushedPacket is the PacketPusher callback of a client session.
func (s *UDPSession) pushedPacket(b []byte, remoteAddr net.Addr, err error) {
	if liberrros.ReadRetryable(err) {
		// Retryable errors are ignored, as the pusher will continue to call back.
		// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
		return
	}
	if err != nil {
		s.notifyReadError(errors.WithStack(err))
		return
	}
	if s.isClosed() {
		return
	}

	if !isValidAddr(remoteAddr) {
		return
	}

	// Ensure the packet comes from the same source.
	if !isSameAddr(remoteAddr, s.remoteAddr) {
		DefaultSnmp.increaseInErrs()
		return
	}

	s.dispatch(b)
}

// pushedPacket is the PacketPusher callback of a Listener.
func (l *Listener) pushedPacket(b []byte, remoteAddr net.Addr, err error) {
	if liberrros.ReadRetryable(err) {
		// Retryable errors are ignored, as the pusher will continue to call back.
		// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
		return
	}
	if err != nil {
		l.notifyReadError(errors.WithStack(err))
		return
	}

	if !isValidAddr(remoteAddr) {
		return
	}

	l.dispatch(b, libnetip.AddrInterface{}, nil, remoteAddr)
}
