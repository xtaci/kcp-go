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

//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package kcp

import (
	"net"
	"syscall"
	"time"

	"github.com/pkg/errors"
	"golang.org/x/net/ipv4"
)

const maxRetry = 36 // ~2s
const maxBackoff = 64 * time.Millisecond

func (s *UDPSession) txGenericUDP(txqueue []ipv4.Message) bool {
	if s.cmsg == nil {
		return false
	}

	nbytes := 0
	npkts := 0
	for k := range txqueue {
		attempt := 0
		backoff := time.Millisecond
	retry:
		// Go's netpoller retries EAGAIN/EWOULDBLOCK/EINTR internally, so those never
		// reach us. ENOBUFS (interface output queue full) is not reflected by kqueue's
		// edge-triggered EVFILT_WRITE, so we retry it here with backoff.
		n, _, err := s.conn.(udpConn).WriteMsgUDP(txqueue[k].Buffers[0], txqueue[k].OOB, txqueue[k].Addr.(*net.UDPAddr))
		if err == nil {
			nbytes += n
			npkts++
			continue
		}

		if !errors.Is(err, syscall.ENOBUFS) {
			s.notifyWriteError(errors.WithStack(err))
			break
		}

		attempt++
		if attempt >= maxRetry {
			// We have retried enough, return with the error.
			s.notifyWriteError(errors.WithStack(err))
			break
		}

		time.Sleep(backoff)
		if backoff >= maxBackoff {
			goto retry
		}
		backoff *= 2
		goto retry
	}

	DefaultSnmp.addOutPkts(npkts)
	DefaultSnmp.addOutBytes(nbytes)
	return true
}

func (s *UDPSession) txGeneric(txqueue []ipv4.Message) {

	nbytes := 0
	npkts := 0
	for k := range txqueue {
		attempt := 0
		backoff := time.Millisecond
	retry:
		// Go's netpoller retries EAGAIN/EWOULDBLOCK/EINTR internally, so those never
		// reach us. ENOBUFS (interface output queue full) is not reflected by kqueue's
		// edge-triggered EVFILT_WRITE, so we retry it here with backoff.
		n, err := s.conn.WriteTo(txqueue[k].Buffers[0], txqueue[k].Addr)
		if err == nil {
			nbytes += n
			npkts++
			continue
		}

		if !errors.Is(err, syscall.ENOBUFS) {
			s.notifyWriteError(errors.WithStack(err))
			break
		}

		attempt++
		if attempt >= maxRetry {
			// We have retried enough, return with the error.
			s.notifyWriteError(errors.WithStack(err))
			break
		}

		time.Sleep(backoff)
		if backoff >= maxBackoff {
			goto retry
		}
		backoff *= 2
		goto retry
	}
	DefaultSnmp.addOutPkts(npkts)
	DefaultSnmp.addOutBytes(nbytes)
}
