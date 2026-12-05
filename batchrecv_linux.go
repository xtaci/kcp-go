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
	"encoding/binary"
	"net"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/xtaci/kcp-go/v5/internal/lib/net/zone"
	"golang.org/x/net/ipv4"
	"golang.org/x/sys/unix"
)

// batchReader provides one receive interface for native and x/net batching.
// x/net creates address objects for each datagram; the native reader keeps
// recvmmsg batching while reusing address and packet storage to reduce
// allocations. x/net remains the fallback for control messages, wrapped
// connections, and architectures that require socketcall.
//
// Native addresses are only valid until the next read. A listener must copy
// an address when creating a session that retains it.
type batchReader struct {
	native *udpBatchReader
	batch  batchConn
	msgs   []ipv4.Message
}

// newBatchReader uses conn for native reception and batch for the x/net fallback.
// withControl requests ancillary data needed by wildcard listeners to identify
// the local destination; the native reader does not collect it.
// A nil reader and nil error means the caller must use a non-batched read loop.
func newBatchReader(conn net.PacketConn, batch batchConn, withControl bool) (*batchReader, error) {
	// Control messages and wrapped connections use x/net. 386 and s390x also
	// use x/net because they require socketcall instead of direct recvmmsg.
	if udp, ok := conn.(*net.UDPConn); ok && !withControl && runtime.GOARCH != "386" && runtime.GOARCH != "s390x" {
		reader, err := newUDPBatchReader(udp)
		if err != nil {
			return nil, err
		}
		return &batchReader{native: reader}, nil
	}
	if batch == nil {
		return nil, nil
	}
	r := &batchReader{batch: batch, msgs: make([]ipv4.Message, batchSize)}
	for i := range r.msgs {
		r.msgs[i].Buffers = [][]byte{make([]byte, maxPacketSize)}
		if withControl {
			r.msgs[i].OOB = make([]byte, cmsgPacketSize)
		}
	}
	return r, nil
}

func (r *batchReader) read() (int, error) {
	if r.native != nil {
		return r.native.read()
	}
	return r.batch.ReadBatch(r.msgs, 0)
}

// addr, packet, and control use an index below the count returned by read.
func (r *batchReader) addr(i int) net.Addr {
	if r.native != nil {
		if addr := r.native.addr(i); addr != nil {
			return addr
		}
		return nil
	}
	return r.msgs[i].Addr
}

func (r *batchReader) packet(i int) []byte {
	// Both implementations reuse packet storage on the next batch read.
	if r.native != nil {
		return r.native.packets[i][:r.native.msgs[i].Len]
	}
	return r.msgs[i].Buffers[0][:r.msgs[i].N]
}

func (r *batchReader) reusableAddr() bool {
	return r.native != nil
}

func (r *batchReader) control(i int) []byte {
	// Only call this when withControl was requested.
	return r.msgs[i].OOB[:r.msgs[i].NN]
}

// udpBatchReader keeps the kernel's message and address buffers between reads.
// Addresses returned by addr are valid only until the next read.
type udpBatchReader struct {
	conn    syscall.RawConn
	msgs    [batchSize]unix.Mmsghdr
	iovecs  [batchSize]unix.Iovec
	addrs   [batchSize]unix.RawSockaddrAny
	packets [batchSize][maxPacketSize]byte
	udpAddr [batchSize]net.UDPAddr
	readFD  func(uintptr) bool
	n       int
	errno   syscall.Errno
}

func newUDPBatchReader(conn *net.UDPConn) (*udpBatchReader, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	r := &udpBatchReader{conn: raw}
	// Reuse the callback as well as the message and address storage.
	r.readFD = r.receive
	for i := range r.msgs {
		r.iovecs[i].Base = &r.packets[i][0]
		r.iovecs[i].SetLen(maxPacketSize)
		r.msgs[i].Hdr.Iov = &r.iovecs[i]
		r.msgs[i].Hdr.SetIovlen(1)
		r.msgs[i].Hdr.Name = (*byte)(unsafe.Pointer(&r.addrs[i]))
	}
	return r, nil
}

func (r *udpBatchReader) read() (int, error) {
	// recvmmsg overwrites Namelen with the actual address length.
	for i := range r.msgs {
		r.msgs[i].Hdr.Namelen = uint32(unsafe.Sizeof(r.addrs[i]))
	}
	r.n, r.errno = 0, 0
	err := r.conn.Read(r.readFD)
	// The kernel writes through pointers into r while the syscall is running.
	runtime.KeepAlive(r)
	if err != nil {
		return 0, err
	}
	if r.errno != 0 {
		return 0, r.errno
	}
	return r.n, nil
}

func (r *udpBatchReader) receive(fd uintptr) bool {
	for {
		count, _, errno := syscall.Syscall6(unix.SYS_RECVMMSG, fd,
			uintptr(unsafe.Pointer(&r.msgs[0])), batchSize, 0, 0, 0)
		if errno == syscall.EINTR {
			continue
		}
		if errno == syscall.EAGAIN {
			// RawConn.Read waits for socket readiness before retrying.
			return false
		}
		r.n, r.errno = int(count), errno
		return true
	}
}

func (r *udpBatchReader) addr(i int) *net.UDPAddr {
	raw := &r.addrs[i]
	addr := &r.udpAddr[i]
	// IP references the reusable sockaddr storage; ports are in network order.
	switch raw.Addr.Family {
	case unix.AF_INET:
		if r.msgs[i].Hdr.Namelen < unix.SizeofSockaddrInet4 {
			return nil
		}
		sa := (*unix.RawSockaddrInet4)(unsafe.Pointer(raw))
		addr.IP = sa.Addr[:]
		addr.Port = int(binary.BigEndian.Uint16(unsafe.Slice((*byte)(unsafe.Pointer(&sa.Port)), 2)))
		addr.Zone = ""
	case unix.AF_INET6:
		if r.msgs[i].Hdr.Namelen < unix.SizeofSockaddrInet6 {
			return nil
		}
		sa := (*unix.RawSockaddrInet6)(unsafe.Pointer(raw))
		addr.IP = sa.Addr[:]
		addr.Port = int(binary.BigEndian.Uint16(unsafe.Slice((*byte)(unsafe.Pointer(&sa.Port)), 2)))
		addr.Zone = zone.Name(int(sa.Scope_id))
	default:
		return nil
	}
	return addr
}
