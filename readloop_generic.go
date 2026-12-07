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
	"github.com/pkg/errors"
	"github.com/xtaci/kcp-go/v5/internal/cmsg"
	liberrors "github.com/xtaci/xlib-go/net/errors"
	libnetip "github.com/xtaci/xlib-go/net/netip"
	"github.com/xtaci/xlib-go/net/reuseaddr"
)

// readLoopGeneric is the standard procedure for reading from a connection
func (s *UDPSession) readLoopGeneric() {
	buf := make([]byte, maxPacketSize)

	for {
		n, remoteAddr, err := s.conn.ReadFrom(buf)
		if liberrors.ReadRetryable(err) {
			// Retryable errors are ignored, as the readLoop will continue.
			// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
			continue
		}
		if err != nil {
			s.notifyReadError(errors.WithStack(err))
			return
		}

		if s.isClosed() {
			return
		}

		if !isValidAddr(remoteAddr) {
			continue
		}

		// Ensure the packet comes from the same source.
		if !isSameAddr(remoteAddr, s.remoteAddr) {
			DefaultSnmp.increaseInErrs()
			continue
		}

		s.dispatch(buf[:n])
	}
}

// readLoopGenericUDP reads one datagram at a time and can reuse addresses when
// the connection supports AddrPort reads. False means the connection does not
// support them; true means this loop handled the connection, including errors.
func (s *UDPSession) readLoopGenericUDP() bool {
	udpConn, ok := s.conn.(udpConn)
	if !ok {
		return false
	}

	buf := make([]byte, maxPacketSize)
	for {
		n, raddr, err := udpConn.ReadFromUDPAddrPort(buf)
		if liberrors.ReadRetryable(err) {
			// Retryable errors are ignored, as the readLoop will continue.
			// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
			continue
		}
		if err != nil {
			s.notifyReadError(errors.WithStack(err))
			return true
		}

		if s.isClosed() {
			return true
		}

		remoteAddr := resolveUDPAddr(raddr)

		// Ensure the packet comes from the same source.
		if !isSameAddr(remoteAddr, s.remoteAddr) {
			DefaultSnmp.increaseInErrs()
			continue
		}
		s.dispatch(buf[:n])
	}
}

// readLoopGeneric is the standard procedure for reading and accepting connections on a listener
func (l *Listener) readLoopGeneric() {
	buf := make([]byte, maxPacketSize)
	for {
		n, remoteAddr, err := l.conn.ReadFrom(buf)
		if liberrors.ReadRetryable(err) {
			// Retryable errors are ignored, as the readLoop will continue.
			// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
			continue
		}
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return
		}

		if !isValidAddr(remoteAddr) {
			continue
		}

		l.dispatch(buf[:n], libnetip.AddrInterface{}, nil, remoteAddr)
	}
}

// readLoopGenericUDP reads individual datagrams and reuses remote addresses
// before dispatching them to the listener's session manager.
func (l *Listener) readLoopGenericUDP() {
	udpConn := l.conn.(udpConn)

	buf := make([]byte, maxPacketSize)
	for {
		n, raddr, err := udpConn.ReadFromUDPAddrPort(buf)
		if liberrors.ReadRetryable(err) {
			// Retryable errors are ignored, as the readLoop will continue.
			// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
			continue
		}
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return
		}

		remoteAddr := resolveUDPAddr(raddr)
		l.dispatch(buf[:n], libnetip.AddrInterface{}, nil, remoteAddr)
	}
}

// readLoopGenericUnspecified receives packets and their local destination addresses.
func (l *Listener) readLoopGenericUnspecified() {
	udpConn := l.conn.(udpConn)

	buf := make([]byte, maxPacketSize)
	oob := make([]byte, cmsgPacketSize)
	for {
		n, nn, _, raddr, err := udpConn.ReadMsgUDPAddrPort(buf, oob)
		if liberrors.ReadRetryable(err) {
			// Retryable errors are ignored, as the readLoop will continue.
			// For example, [windows.WSAEMSGSIZE] is returned when a packet is larger than the receive buffer.
			continue
		}
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return
		}

		// The destination is required to select the reply source and session key.
		laddr, err := cmsg.ParseControlMessage(oob[:nn])
		if err != nil {
			continue
		}

		if !isUnicast(laddr.Addr()) {
			continue
		}

		localAddr := reuseaddr.ResolveUDPAddr(laddr, l.localPort)
		remoteAddr := resolveUDPAddr(raddr)
		l.dispatch(buf[:n], laddr, localAddr, remoteAddr)
	}
}
