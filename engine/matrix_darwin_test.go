package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

func TestRejectWrongDesktopBeforeDial(t *testing.T) {
	for _, tc := range []struct{ platform, op string }{
		{"darwin", "rdp"}, {"windows", "tcp"}, {"windows", "udp"}, {"windows", "stream"}, {"windows", "rdp"},
	} {
		a := &endpoint{self: DeviceInfo{Platform: tc.platform}}
		a.allow.Store(tc.op != "rdp" || tc.platform != "windows")
		a.sharing.Store(true)
		left, right := net.Pipe()
		go a.incomingConn(right)
		left.SetDeadline(time.Now().Add(2 * time.Second))
		check(t, put(left, Message{Op: tc.op, Self: DeviceInfo{Platform: "darwin"}}))
		response, err := get(left)
		left.Close()
		check(t, err)
		if response.Error == "" {
			t.Fatal("accepted incompatible or disabled desktop")
		}
	}
}

// Use the actual Linux executables and SSH transport, with a local echo fixture
// in place of each remote desktop. This test never logs in to a desktop.
func TestDiscoveryMatrixViaSSH(t *testing.T) {
	server := testServer(t)
	dir := os.Getenv("SCREENMESH_AGENTS")
	if dir == "" {
		t.Skip("set SCREENMESH_AGENTS")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type peer struct {
		session *yamux.Session
		info    DeviceInfo
	}
	join := func(platform string) peer {
		session, _, err := openSSH(ctx, server, dir)
		check(t, err)
		t.Cleanup(func() { session.Close() })
		var id [10]byte
		rand.Read(id[:])
		d := DeviceInfo{ID: hex.EncodeToString(id[:]), Platform: platform, Name: "ScreenMesh test", Sharing: true}
		c, _, err := query(session, Message{Op: "join", Self: d}, 5*time.Second)
		check(t, err)
		c.Close()
		return peer{session, d}
	}
	mac, win, pc, old := join("darwin"), join("windows"), join("windows"), join("")
	find := func(from, to peer, want bool) {
		c, m, err := query(from.session, Message{Op: "list", Self: from.info}, 5*time.Second)
		check(t, err)
		c.Close()
		for _, d := range m.Devices {
			if d.ID == to.info.ID && d.Platform == to.info.Platform && d.Sharing == want {
				return
			}
		}
		t.Fatalf("missing %s -> %s (sharing=%t)", from.info.Platform, to.info.Platform, want)
	}
	find(mac, win, true)
	find(win, mac, true)
	find(win, pc, true)
	find(old, win, false)
	find(win, old, true)
	probe := func(from, to peer, op string, ok bool) {
		t.Helper()
		done := make(chan error, 1)
		if ok {
			go func() {
				c, err := to.session.Accept()
				if err != nil {
					done <- err
					return
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				m, err := get(c)
				if err == nil && (m.Op != op || m.Self.ID != from.info.ID || m.Self.Platform != from.info.Platform) {
					err = fmt.Errorf("incorrect peer or op")
				}
				if err == nil {
					err = put(c, Message{Op: "ok"})
				}
				var b [4]byte
				if err == nil {
					_, err = io.ReadFull(c, b[:])
				}
				if err == nil {
					_, err = c.Write(b[:])
				}
				done <- err
			}()
		}
		c, m, err := query(from.session, Message{Op: op, Dest: to.info.ID}, 6*time.Second)
		if !ok {
			if err == nil || m.Error == "" {
				t.Fatalf("expected explicit rejection of %s", op)
			}
			return
		}
		check(t, err)
		defer c.Close()
		if m.Self.ID != to.info.ID || !m.Self.accepts(from.info, op) {
			t.Fatal("wrong response")
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		_, err = c.Write([]byte("mesh"))
		check(t, err)
		var b [4]byte
		_, err = io.ReadFull(c, b[:])
		check(t, err)
		check(t, <-done)
		if string(b[:]) != "mesh" {
			t.Fatal("data mismatch")
		}
	}
	probe(mac, win, "tcp", false)
	probe(win, mac, "rdp", false)
	probe(mac, win, "udp", false)
	probe(win, mac, "stream", false)
	probe(mac, win, "rdp", true)
	probe(win, mac, "tcp", true)
	probe(win, pc, "rdp", true)
	probe(win, old, "tcp", true)
	win.info.Sharing = false
	find(win, mac, true)
	find(mac, win, false)
	probe(mac, win, "rdp", false)
}

// Exercise the actual viewer and host TCP handlers as well as the SSH relay.
// Bind our fixture first. Never send test traffic to an existing RDP service.
func TestRDPProxyViaSSH(t *testing.T) {
	server := testServer(t)
	dir := os.Getenv("SCREENMESH_AGENTS")
	if dir == "" {
		t.Skip("set SCREENMESH_AGENTS")
	}
	service, err := net.Listen("tcp4", "127.0.0.1:3389")
	if err != nil {
		t.Skip("3389 is already in use")
	}
	defer service.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	join := func(platform string) *endpoint {
		session, _, err := openSSH(ctx, server, dir)
		check(t, err)
		t.Cleanup(func() { session.Close() })
		var id [10]byte
		rand.Read(id[:])
		d := DeviceInfo{ID: hex.EncodeToString(id[:]), Platform: platform, Name: "ScreenMesh test", Sharing: true}
		c, _, err := query(session, Message{Op: "join", Self: d}, 5*time.Second)
		check(t, err)
		c.Close()
		a := &endpoint{session: session, self: d}
		a.allow.Store(true)
		a.sharing.Store(true)
		return a
	}
	host, viewer := join("windows"), join("darwin")
	go func() {
		for {
			c, e := host.session.Accept()
			if e != nil {
				return
			}
			go host.incomingConn(c)
		}
	}()
	go func() {
		for {
			conn, e := service.Accept()
			if e != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	check(t, err)
	defer listener.Close()
	end := make(chan struct{})
	go func() {
		viewer.serveProxy(ctx, listener, command{Op: "rdp", ID: host.self.ID})
		close(end)
	}()
	for range 2 {
		c, err := net.DialTimeout("tcp4", listener.Addr().String(), 2*time.Second)
		check(t, err)
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		var payload, reply [8192]byte
		rand.Read(payload[:])
		_, err = c.Write(payload[:])
		check(t, err)
		_, err = io.ReadFull(c, reply[:])
		check(t, err)
		if payload != reply {
			t.Fatal("proxy altered bytes")
		}
	}
	cancel()
	select {
	case <-end:
	case <-time.After(5 * time.Second):
		t.Fatal("RDP proxy did not stop")
	}
}
