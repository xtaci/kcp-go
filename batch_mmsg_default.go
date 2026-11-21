//go:build !(kcp_mmsg_on || kcp_mmsg_off)

package kcp

import (
	"net"
	"runtime"

	"github.com/xtaci/xlib-go/net/netio/batch"
)

func useBatchConn() bool {
	switch runtime.GOOS {
	case "linux", "android":
		return true
	case "darwin", "ios":
		// darwin requires exprtimental_darwin_mmsg to be enabled.
		// if build tag is not set, [batch.NewPacketConn] will return error.
		// so we keep it true to avoid user configure too many build arguments.
		return true
	default:
		return false
	}
}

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
