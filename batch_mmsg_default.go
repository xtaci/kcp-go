//go:build !(kcp_mmsg_on || kcp_mmsg_off)

package kcp

import (
	"net"
	"runtime"

	"github.com/xtaci/xlib-go/net/netio/batch"
)

// useBatchConn selects the default for session batch connections when neither
// kcp_mmsg_on nor kcp_mmsg_off is set. This only controls the attempt:
// newBatchConn still relies on the batch package to accept the connection.
// Listener receive loops probe batch support independently.
func useBatchConn() bool {
	switch runtime.GOOS {
	case "linux", "android":
		return true
	case "darwin", "ios":
		// The batch package requires experimental_darwin_mmsg on Darwin.
		// Without it, NewPacketConn rejects ordinary UDP connections.
		return true
	default:
		return false
	}
}

// newBatchConn returns nil when session batching is disabled or when the batch
// package rejects the connection. The session then uses per-packet I/O.
func newBatchConn(conn net.PacketConn) batch.Conn {
	if !useBatchConn() {
		return nil
	}

	batchConn, err := batch.NewPacketConn(conn)
	if err != nil {
		return nil
	}

	return batchConn
}
