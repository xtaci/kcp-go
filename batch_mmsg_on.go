//go:build kcp_mmsg_on

package kcp

import (
	"net"

	"github.com/xtaci/xlib-go/net/netio/batch"
)

func newBatchConn(conn net.PacketConn) batch.Conn {
	batchConn, err := batch.NewPacketConn(conn)
	if err != nil {
		return nil
	}

	return batchConn
}
