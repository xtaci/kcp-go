package kcp

import (
	"io"
	"net"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xtaci/xlib-go/net/netio/batch"
	"golang.org/x/net/ipv4"
)

type countingBatchConn struct {
	*net.UDPConn
	batchConn batch.Conn
	reads     atomic.Int64
	writes    atomic.Int64
}

func newCountingBatchConn(t *testing.T, ip net.IP) *countingBatchConn {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	batchConn, err := batch.NewPacketConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	return &countingBatchConn{UDPConn: conn, batchConn: batchConn}
}

func (c *countingBatchConn) ReadBatch(msgs []ipv4.Message, flags int) (int, error) {
	c.reads.Add(1)
	return c.batchConn.ReadBatch(msgs, flags)
}

func (c *countingBatchConn) WriteBatch(msgs []ipv4.Message, flags int) (int, error) {
	c.writes.Add(1)
	return c.batchConn.WriteBatch(msgs, flags)
}

// Expose batch I/O without exposing the UDP-specific methods.
type countingBatchPacketConn struct {
	net.PacketConn
	batch.Conn
}

func TestBatchBuildTag(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("build information unavailable")
	}
	wantBatch := true
	for _, setting := range info.Settings {
		if setting.Key == "-tags" {
			for _, tag := range strings.FieldsFunc(setting.Value, func(r rune) bool {
				return r == ',' || r == ' '
			}) {
				if tag == "kcp_mmsg_off" {
					wantBatch = false
				}
			}
		}
	}

	for _, tt := range []struct {
		name     string
		bindIP   net.IP
		packetIO bool
	}{
		{name: "udp", bindIP: net.IPv4(127, 0, 0, 1)},
		{name: "wildcard", bindIP: net.IPv4zero},
		{name: "packet-conn", bindIP: net.IPv4(127, 0, 0, 1), packetIO: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			serverConn := newCountingBatchConn(t, tt.bindIP)
			var conn net.PacketConn = serverConn
			if tt.packetIO {
				conn = &countingBatchPacketConn{PacketConn: serverConn, Conn: serverConn}
			}
			listener, err := ServeConn(nil, 0, 0, conn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { listener.Close() })
			if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}

			clientConn := newCountingBatchConn(t, net.IPv4(127, 0, 0, 1))
			destination := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: serverConn.LocalAddr().(*net.UDPAddr).Port}
			client, err := NewConn4(1, destination, nil, 0, 0, false, clientConn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { client.Close() })
			if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := client.Write([]byte("request")); err != nil {
				t.Fatal(err)
			}

			server, err := listener.AcceptKCP()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { server.Close() })
			if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			request := make([]byte, len("request"))
			if _, err := io.ReadFull(server, request); err != nil {
				t.Fatal(err)
			}
			if string(request) != "request" {
				t.Fatalf("request = %q", request)
			}
			if _, err := server.Write([]byte("reply")); err != nil {
				t.Fatal(err)
			}
			reply := make([]byte, len("reply"))
			if _, err := io.ReadFull(client, reply); err != nil {
				t.Fatal(err)
			}
			if string(reply) != "reply" {
				t.Fatalf("reply = %q", reply)
			}

			for _, count := range []struct {
				name  string
				calls int64
			}{
				{"listener read", serverConn.reads.Load()},
				{"server write", serverConn.writes.Load()},
				{"client read", clientConn.reads.Load()},
				{"client write", clientConn.writes.Load()},
			} {
				if (count.calls > 0) != wantBatch {
					t.Errorf("%s: %d batch calls, want batching = %v", count.name, count.calls, wantBatch)
				}
			}
		})
	}
}
