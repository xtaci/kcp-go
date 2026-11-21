//go:build kcp_mmsg_off

package kcp

import (
	"net"

	"github.com/xtaci/xlib-go/net/netio/batch"
)

func newBatchConn(conn net.PacketConn) batch.Conn {
	return nil
}
