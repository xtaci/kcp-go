package kcp

import (
	"net"
	"sync/atomic"
	"time"
	"weak"

	"net/netip"

	"github.com/puzpuzpuz/xsync/v4"
	"github.com/xtaci/kcp-go/v5/internal/cmsg"
	libnetip "github.com/xtaci/xlib-go/net/netip"
)

var (
	initialized         atomic.Bool
	cacheControlMessage = xsync.NewMap[libnetip.AddrInterface, weak.Pointer[[]byte]]()
	cacheUDPAddr        = xsync.NewMap[netip.AddrPort, weak.Pointer[net.UDPAddr]]()
)

// lazyinit starts cache cleanup if it hasn't been started already.
func lazyinit() {
	if initialized.Swap(true) {
		return
	}

	go cacheCleanup()
}

// cacheCleanup periodically removes entries whose cached values were collected.
func cacheCleanup() {
	for range time.Tick(10 * time.Minute) {
		cacheControlMessage.DeleteMatching(func(_ libnetip.AddrInterface, v weak.Pointer[[]byte]) (bool, bool) {
			return v.Value() == nil, false
		})
		cacheUDPAddr.DeleteMatching(func(_ netip.AddrPort, v weak.Pointer[net.UDPAddr]) (bool, bool) {
			return v.Value() == nil, false
		})
	}
}

// resolveUDPAddr returns a cached UDP address for the local interface and port.
func resolveUDPAddr(addr netip.AddrPort) (ret *net.UDPAddr) {
	lazyinit()

	v, _ := cacheUDPAddr.Load(addr)
	if ret = v.Value(); ret != nil {
		return
	}

	cacheUDPAddr.Compute(addr, func(v weak.Pointer[net.UDPAddr], _ bool) (weak.Pointer[net.UDPAddr], xsync.ComputeOp) {
		if ret = v.Value(); ret != nil {
			return v, xsync.CancelOp
		}

		ret = net.UDPAddrFromAddrPort(addr)
		return weak.Make(ret), xsync.UpdateOp
	})
	return
}

// acquireControlMessage returns a cached send control message for the local interface.
func acquireControlMessage(laddr libnetip.AddrInterface) (ret *[]byte) {
	lazyinit()

	v, _ := cacheControlMessage.Load(laddr)
	if ret = v.Value(); ret != nil {
		return
	}

	cacheControlMessage.Compute(laddr, func(v weak.Pointer[[]byte], _ bool) (weak.Pointer[[]byte], xsync.ComputeOp) {
		if ret = v.Value(); ret != nil {
			return v, xsync.CancelOp
		}

		ret = cmsg.BuildControlMessage(laddr)
		return weak.Make(ret), xsync.UpdateOp
	})
	return
}
