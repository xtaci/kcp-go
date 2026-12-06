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

	"github.com/pkg/errors"
	"github.com/xtaci/kcp-go/v5/internal/cmsg"
	"github.com/xtaci/xlib-go/net/netio/batch"
	libnetip "github.com/xtaci/xlib-go/net/netip"
	"github.com/xtaci/xlib-go/net/reuseaddr"
	"golang.org/x/net/ipv4"
)

const (
	batchSize = 256 // max packets per recvmmsg/sendmmsg call
)

// readLoopBatch receives multiple packets per call when a session batch
// connection is available (using recvmmsg on Linux). It returns false only if
// batching was not started; read errors do not trigger fallback.
func (s *UDPSession) readLoopBatch() bool {
	if s.batchConn == nil {
		return false
	}

	// Allocate the message descriptors and packet buffers once, then reuse them
	// for each batch instead of allocating a buffer for every datagram.
	msgs := make([]ipv4.Message, batchSize)
	for k := range msgs {
		msgs[k].Buffers = [][]byte{make([]byte, maxPacketSize)}
	}

	for {
		count, err := s.batchConn.ReadBatch(msgs, 0)
		if err != nil {
			s.notifyReadError(errors.WithStack(err))
			break
		}

		if s.isClosed() {
			break
		}

		// ReadBatch updates only the first count messages.
		for i := range count {
			msg := &msgs[i]

			if !isValidAddr(msg.Addr) {
				continue
			}

			// Ensure the packet comes from the same source.
			if !isSameAddr(msg.Addr, s.remoteAddr) {
				DefaultSnmp.increaseInErrs()
				continue
			}

			// The source and packet size have been validated.
			s.dispatch(msg.Buffers[0][:msg.N])
		}
	}
	return true
}

// readLoopBatch probes the listener connection directly, independently of the
// session batch build tags. It returns false only if the probe fails. After a
// successful probe, read errors are reported to the listener without fallback.
func (l *Listener) readLoopBatch() bool {
	batchConn, err := batch.NewPacketConn(l.conn)
	if err != nil {
		return false
	}

	msgs := make([]ipv4.Message, batchSize)
	for k := range msgs {
		msgs[k].Buffers = [][]byte{make([]byte, maxPacketSize)}
	}

	for {
		count, err := batchConn.ReadBatch(msgs, 0)
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return true
		}

		for i := range count {
			msg := &msgs[i]

			if !isValidAddr(msg.Addr) {
				continue
			}

			l.dispatch(msg.Buffers[0][:msg.N], libnetip.AddrInterface{}, nil, msg.Addr)
		}
	}
}

// readLoopBatchUDP receives packets from a UDP listener. As in readLoopBatch,
// only a failed batch probe selects the generic receive loop.
func (l *Listener) readLoopBatchUDP() bool {
	batchConn, err := batch.NewPacketConn(l.conn)
	if err != nil {
		return false
	}

	msgs := make([]ipv4.Message, batchSize)
	for k := range msgs {
		msgs[k].Buffers = [][]byte{make([]byte, maxPacketSize)}
	}

	for {
		count, err := batchConn.ReadBatch(msgs, 0)
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return true
		}

		for i := range count {
			msg := &msgs[i]

			remoteAddr, ok := msg.Addr.(*net.UDPAddr)
			if !ok || remoteAddr == nil {
				continue
			}

			l.dispatch(msg.Buffers[0][:msg.N], libnetip.AddrInterface{}, nil, remoteAddr)
		}
	}
}

// readLoopBatchUnspecified also reads destination control messages for a
// wildcard listener. The destination and interface are part of the session
// key and determine the source address used for replies.
func (l *Listener) readLoopBatchUnspecified() bool {
	batchConn, err := batch.NewPacketConn(l.conn)
	if err != nil {
		return false
	}

	// Each datagram needs its own control-message buffer as well as payload
	// storage; both are reused on subsequent reads.
	msgs := make([]ipv4.Message, batchSize)
	for k := range msgs {
		msgs[k].Buffers = [][]byte{make([]byte, maxPacketSize)}
		msgs[k].OOB = make([]byte, cmsgPacketSize)
	}

	for {
		count, err := batchConn.ReadBatch(msgs, 0)
		if err != nil {
			l.notifyReadError(errors.WithStack(err))
			return true
		}

		for i := range count {
			msg := &msgs[i]

			remoteAddr, ok := msg.Addr.(*net.UDPAddr)
			if !ok || remoteAddr == nil {
				continue
			}

			// A missing or invalid destination cannot safely select a session
			// or reply source, so drop the packet rather than guess.
			laddr, err := cmsg.ParseControlMessage(msg.OOB[:msg.NN])
			if err != nil {
				continue
			}

			if !isUnicast(laddr.Addr()) {
				continue
			}

			localAddr := reuseaddr.ResolveUDPAddr(laddr, l.localPort)
			l.dispatch(msg.Buffers[0][:msg.N], laddr, localAddr, remoteAddr)
		}
	}
}
