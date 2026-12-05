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

//go:build linux

package kcp

import (
	"net"

	"github.com/pkg/errors"
	"github.com/xtaci/kcp-go/v5/internal/cmsg"
	libnetip "github.com/xtaci/kcp-go/v5/internal/lib/net/netip"
)

const (
	batchSize = 256 // max packets per recvmmsg/sendmmsg call
)

// readLoop is the optimized Linux read loop, using the recvmmsg syscall to
// receive multiple UDP packets in a single system call.
func (s *UDPSession) readLoop() {
	reader, err := newBatchReader(s.conn, s.platform.batchConn, false)
	if err != nil {
		s.notifyReadError(errors.WithStack(err))
		return
	}
	if reader == nil {
		s.readLoopGeneric()
		return
	}

	for {
		count, err := reader.read()
		if err != nil {
			s.notifyReadError(errors.WithStack(err))
			return
		}

		if s.isClosed() {
			return
		}

		for i := range count {
			addr := reader.addr(i)
			if !isValidAddr(addr) {
				continue
			}

			// Ensure the packet comes from the same source.
			if !isSameAddr(addr, s.remoteAddr) {
				DefaultSnmp.increaseInErrs()
				continue
			}

			// The source and packet size have been validated.
			s.dispatch(reader.packet(i))
		}
	}
}

// readLoop is the optimized Linux read loop, using the recvmmsg syscall to
// receive multiple UDP packets in a single system call.
func (l *Listener) readLoop() {
	reader, err := newBatchReader(l.conn, newBatchConn(l.conn), false)
	if err != nil {
		l.notifyReadError(errors.WithStack(err))
		return
	}
	if reader == nil {
		l.readLoopGeneric()
		return
	}

	for {
		count, err := reader.read()
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return
		}

		for i := range count {
			addr := reader.addr(i)
			if !isValidAddr(addr) {
				continue
			}

			l.dispatchPacket(reader.packet(i), libnetip.AddrInterface{}, nil, addr, reader.reusableAddr())
		}
	}
}

// readLoopUDP is the optimized Linux read loop, using the recvmmsg syscall to
// receive multiple UDP packets in a single system call.
func (l *Listener) readLoopUDP() {
	reader, err := newBatchReader(l.conn, newBatchConn(l.conn), false)
	if err != nil {
		l.notifyReadError(errors.WithStack(err))
		return
	}
	if reader == nil {
		l.readLoopUDPGeneric()
		return
	}

	for {
		count, err := reader.read()
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return
		}

		for i := range count {
			remoteAddr, ok := reader.addr(i).(*net.UDPAddr)
			if !ok || remoteAddr == nil {
				continue
			}

			l.dispatchPacket(reader.packet(i), libnetip.AddrInterface{}, nil, remoteAddr, reader.reusableAddr())
		}
	}
}

// readLoopUnspecified reads packet destinations in batches using recvmmsg.
func (l *Listener) readLoopUnspecified() {
	reader, err := newBatchReader(l.conn, newBatchConn(l.conn), true)
	if err != nil {
		l.notifyReadError(errors.WithStack(err))
		return
	}
	if reader == nil {
		l.readLoopUnspecifiedGeneric()
		return
	}

	for {
		count, err := reader.read()
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return
		}

		for i := range count {
			remoteAddr, ok := reader.addr(i).(*net.UDPAddr)
			if !ok || remoteAddr == nil {
				continue
			}

			laddr, err := cmsg.ParseControlMessage(reader.control(i))
			if err != nil {
				continue
			}

			if !isUnicast(laddr.Addr()) {
				continue
			}

			localAddr := cmsg.ResolveUDPAddr(laddr, l.localPort)
			l.dispatch(reader.packet(i), laddr, localAddr, remoteAddr)
		}
	}
}
