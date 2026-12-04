//go:build linux

package kcp

import (
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestUDPBatchReaderDeadline(t *testing.T) {
	if runtime.GOARCH == "386" || runtime.GOARCH == "s390x" {
		t.Skip("these architectures use the x/net batch reader")
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader, err := newUDPBatchReader(conn)
	if err != nil {
		t.Fatal(err)
	}

	if err := conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.read(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read deadline error = %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}

	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	if _, err := sender.WriteToUDP([]byte("test"), conn.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	count, err := reader.read()
	if err != nil || count != 1 {
		t.Fatalf("read = %d, %v", count, err)
	}
	addr := reader.addr(0)
	if addr == nil || !isSameUDPAddr(addr, sender.LocalAddr().(*net.UDPAddr)) {
		t.Fatalf("source = %v, want %v", addr, sender.LocalAddr())
	}
	if got := string(reader.packets[0][:reader.msgs[0].Len]); got != "test" {
		t.Fatalf("packet = %q", got)
	}
	for _, payload := range []string{"one", "two"} {
		if _, err := sender.WriteToUDP([]byte(payload), conn.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
	}
	count, err = reader.read()
	if err != nil || count != 2 {
		t.Fatalf("batch read = %d, %v, want 2 packets", count, err)
	}
	for i, want := range []string{"one", "two"} {
		if addr := reader.addr(i); addr == nil || !isSameUDPAddr(addr, sender.LocalAddr().(*net.UDPAddr)) {
			t.Fatalf("source %d = %v, want %v", i, addr, sender.LocalAddr())
		}
		if got := string(reader.packets[i][:reader.msgs[i].Len]); got != want {
			t.Fatalf("packet %d = %q, want %q", i, got, want)
		}
	}
}

type wrappedBatchUDPConn struct {
	*net.UDPConn
}

func TestBatchReaderFallback(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	wrapped := &wrappedBatchUDPConn{conn}
	reader, err := newBatchReader(wrapped, newBatchConn(wrapped), false)
	if err != nil || reader == nil || reader.native != nil {
		t.Fatalf("fallback reader = %v, error %v", reader, err)
	}

	sender, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := sender.WriteToUDP([]byte("test"), conn.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	count, err := reader.read()
	if err != nil || count != 1 {
		t.Fatalf("fallback read = %d, %v", count, err)
	}
	if !isSameAddr(reader.addr(0), sender.LocalAddr()) || string(reader.packet(0)) != "test" {
		t.Fatalf("fallback packet = %q from %v", reader.packet(0), reader.addr(0))
	}
}

func TestBatchReaderFallbackSession(t *testing.T) {
	bind := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	serverSocket, err := net.ListenUDP("udp4", bind)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSocket.Close()
	listener, err := ServeConn(nil, 0, 0, &wrappedBatchUDPConn{serverSocket})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}

	clientSocket, err := net.ListenUDP("udp4", bind)
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewConn4(1, serverSocket.LocalAddr(), nil, 0, 0, true, &wrappedBatchUDPConn{clientSocket})
	if err != nil {
		clientSocket.Close()
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte("test")); err != nil {
		t.Fatal(err)
	}
	server, err := listener.AcceptKCP()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := server.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(server, buf); err != nil || string(buf) != "test" {
		t.Fatalf("server read = %q, error %v", buf, err)
	}
	if _, err := server.Write(buf); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(client, buf); err != nil || string(buf) != "test" {
		t.Fatalf("client read = %q, error %v", buf, err)
	}
}

func TestUDPBatchReaderRejectsUnexpectedPeer(t *testing.T) {
	listen := func() *net.UDPConn {
		t.Helper()
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	peer := listen()
	defer peer.Close()
	stranger := listen()
	defer stranger.Close()
	socket := listen()
	sess, err := NewConn4(1, peer.LocalAddr(), nil, 0, 0, true, socket)
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := stranger.WriteToUDP(updaterTestKCPPacket([]byte("bad")), socket.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	if err := sess.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 3)
	if _, err := sess.Read(buf); !errors.Is(err, errTimeout) {
		t.Fatalf("unexpected peer was not rejected: %v", err)
	}

	if err := sess.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.WriteToUDP(updaterTestKCPPacket([]byte("yes")), socket.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(sess, buf); err != nil || string(buf) != "yes" {
		t.Fatalf("expected peer data = %q, error %v", buf, err)
	}
}
