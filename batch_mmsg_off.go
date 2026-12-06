//go:build kcp_mmsg_off

package kcp

import (
	"net"

	"github.com/xtaci/xlib-go/net/netio/batch"
)

// newBatchConn disables batching for clients and listeners, including accepted
// sessions that share the listener's batch connection.
func newBatchConn(conn net.PacketConn) batch.Conn {
	return nil
}
