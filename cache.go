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

// Weak values let cached objects be collected when no session or read loop
// holds them; cleanup removes stale map entries separately. The UDP cache is
// used by generic AddrPort reads; the batch package has its own address cache.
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
// Until the next sweep, stale keys remain in the maps.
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

// resolveUDPAddr reuses UDP addresses for the generic receive path. A cache
// hit avoids converting the same AddrPort for every packet. A cleared weak
// reference is treated as a miss and replaced. The returned address may be
// shared and must not be modified by internal callers.
func resolveUDPAddr(addr netip.AddrPort) (ret *net.UDPAddr) {
	lazyinit()

	v, _ := cacheUDPAddr.Load(addr)
	if ret = v.Value(); ret != nil {
		return
	}

	// Another goroutine may have populated the cache since Load.
	cacheUDPAddr.Compute(addr, func(v weak.Pointer[net.UDPAddr], _ bool) (weak.Pointer[net.UDPAddr], xsync.ComputeOp) {
		if ret = v.Value(); ret != nil {
			return v, xsync.CancelOp
		}

		ret = net.UDPAddrFromAddrPort(addr)
		return weak.Make(ret), xsync.UpdateOp
	})
	return
}

// acquireControlMessage returns a shared, immutable send control message for
// the local interface. Sessions retain a strong reference while using it; a
// later miss rebuilds the message if the previous value was collected.
func acquireControlMessage(laddr libnetip.AddrInterface) (ret *[]byte) {
	lazyinit()

	v, _ := cacheControlMessage.Load(laddr)
	if ret = v.Value(); ret != nil {
		return
	}

	// Recheck under Compute in case another session populated the entry.
	cacheControlMessage.Compute(laddr, func(v weak.Pointer[[]byte], _ bool) (weak.Pointer[[]byte], xsync.ComputeOp) {
		if ret = v.Value(); ret != nil {
			return v, xsync.CancelOp
		}

		ret = cmsg.BuildControlMessage(laddr)
		return weak.Make(ret), xsync.UpdateOp
	})
	return
}
