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
	"golang.org/x/net/ipv4"
)

// txBatch sends multiple packets per call when a batch connection exists
// (using sendmmsg on Linux). It returns false only when batching is unavailable;
// write errors are reported rather than retried through the generic path.
func (s *UDPSession) txBatch(txqueue []ipv4.Message) bool {
	if s.batchConn == nil {
		return false
	}

	nbytes := 0
	npkts := 0
	for len(txqueue) > 0 {
		n, err := s.batchConn.WriteBatch(txqueue, 0)
		if err != nil {
			s.notifyWriteError(errors.WithStack(err))
			break
		}

		// A successful batch may send only a prefix; count that prefix and retry
		// the remaining messages without sending the completed packets again.
		for k := range txqueue[:n] {
			nbytes += len(txqueue[k].Buffers[0])
		}
		npkts += n
		txqueue = txqueue[n:]
	}

	DefaultSnmp.addOutPkts(npkts)
	DefaultSnmp.addOutBytes(nbytes)
	return true
}
