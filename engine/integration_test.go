//go:build darwin

package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/hashicorp/yamux"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestNative(t *testing.T) {
	h, a := net.Pipe()
	v, b := net.Pipe()
	defer h.Close()
	defer v.Close()
	var r router
	check(t, r.start("127.0.0.1:0"))
	defer r.udp.Close()
	go r.attach(0, a)
	go r.attach(1, b)
	testRoutes(t, h, v, r.udp.LocalAddr().String(), true)
}
func TestViaSSH(t *testing.T) {
	dir := os.Getenv("SCREENMESH_AGENTS")
	if dir == "" {
		t.Skip("set SCREENMESH_AGENTS to folder with compressed Linux programs")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, host, e := openSSH(ctx, testServer(t), dir)
	check(t, e)
	defer a.Close()
	b, _, e := openSSH(ctx, testServer(t), dir)
	check(t, e)
	defer b.Close()
	for i, c := range []*yamux.Session{a, b} {
		m, _, e := query(c, Message{Op: "join", Self: DeviceInfo{ID: strings.Repeat(strconv.Itoa(i+1), 20), Name: "tunnel test", Sharing: true}}, 5*time.Second)
		check(t, e)
		m.Close()
	}
	type result struct {
		c net.Conn
		m Message
		e error
	}
	accepted := make(chan result, 1)
	go func() {
		c, e := a.Accept()
		if e != nil {
			accepted <- result{e: e}
			return
		}
		m, e := get(c)
		if e == nil {
			e = put(c, Message{Op: "ok"})
		}
		accepted <- result{c, m, e}
	}()
	v, m, e := query(b, Message{Op: "udp", Dest: strings.Repeat("1", 20)}, 8*time.Second)
	check(t, e)
	defer v.Close()
	got := <-accepted
	check(t, got.e)
	defer got.c.Close()
	if m.Port != got.m.Port || m.Port == 0 {
		t.Fatal("UDP port negotiation failed")
	}
	t.Log("SSH negotiated UDP relay port", m.Port)
	testRoutes(t, got.c, v, net.JoinHostPort(host, strconv.Itoa(m.Port)), os.Getenv("SCREENMESH_DIRECT") == "1", m.IPv6)
}
func testRoutes(t *testing.T, h, v net.Conn, ep string, direct bool, v6 ...string) {
	bh, bv := newBind(), newBind()
	lh, e := bh.attach(h, ep, v6...)
	check(t, e)
	lv, e := bv.attach(v, ep, v6...)
	check(t, e)
	time.Sleep(time.Second)
	t.Logf("native relay UDP host=%v viewer=%v", lh.direct(), lv.direct())
	if direct && (!lh.direct() || !lv.direct()) {
		t.Fatal("native UDP required")
	}
	ka, _ := ecdh.X25519().GenerateKey(rand.Reader)
	kb, _ := ecdh.X25519().GenerateKey(rand.Reader)
	setup := func(name string, b *tunnelBind) *netstack.Net {
		own, _ := ips(name)
		dev, stack, e := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(own)}, nil, mtu)
		check(t, e)
		from, to := ka, kb
		if name == "viewer" {
			from, to = kb, ka
		}
		d, e := startTunnel(dev, b, from.Bytes(), hex.EncodeToString(to.PublicKey().Bytes()), name)
		check(t, e)
		t.Cleanup(d.Close)
		return stack
	}
	host, viewer := setup("host", bh), setup("viewer", bv)
	for _, port := range []uint16{5900, 5901, 5902} {
		a, z := netip.AddrPortFrom(netip.MustParseAddr(virtualHost), port), netip.AddrPortFrom(netip.MustParseAddr(virtualViewer), port)
		first, e := host.ListenUDPAddrPort(a)
		check(t, e)
		defer first.Close()
		second, e := viewer.ListenUDPAddrPort(z)
		check(t, e)
		defer second.Close()
		for _, n := range []int{31, 1210, 1440} {
			t.Log("udp size", n)
			payload := bytes.Repeat([]byte{byte(port)}, n)
			recv := make([]byte, 2048)
			first.SetDeadline(time.Now().Add(8 * time.Second))
			second.SetDeadline(time.Now().Add(8 * time.Second))
			_, e = first.WriteTo(payload, net.UDPAddrFromAddrPort(z))
			check(t, e)
			j, _, e := second.ReadFrom(recv)
			check(t, e)
			if !bytes.Equal(recv[:j], payload) {
				t.Fatal("mismatch")
			}
			_, e = second.WriteTo(payload, net.UDPAddrFromAddrPort(a))
			check(t, e)
			j, _, e = first.ReadFrom(recv)
			check(t, e)
			if !bytes.Equal(recv[:j], payload) {
				t.Fatal("mismatch")
			}
		}
		t.Log("bidirectional UDP verified", port)
	}
	a := netip.MustParseAddrPort(virtualHost + ":5900")
	listener, e := host.ListenTCPAddrPort(a)
	check(t, e)
	defer listener.Close()
	go func() {
		c, e := listener.Accept()
		if e == nil {
			defer c.Close()
			io.Copy(c, c)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	c, e := viewer.DialContextTCPAddrPort(ctx, a)
	check(t, e)
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second * 10))
	data := bytes.Repeat([]byte("ScreenMesh"), 10000)
	_, e = c.Write(data)
	check(t, e)
	buf := make([]byte, len(data))
	_, e = io.ReadFull(c, buf)
	check(t, e)
	if !bytes.Equal(data, buf) {
		t.Fatal("TCP mismatch")
	}
	t.Log("TCP 5900 passed inside tunnel")
	for i, leg := range []*link{lh, lv} {
		t.Logf("side=%d family=%d UDP sent/received=%d/%d SSH data sent/received=%d/%d", i, leg.family(), leg.udpTx.Load(), leg.udpRx.Load(), leg.sshTx.Load(), leg.sshRx.Load())
		if direct && (leg.udpTx.Load() < 100000 || leg.udpRx.Load() < 100000 || leg.sshTx.Load() != 0 || leg.sshRx.Load() != 0) {
			t.Fatal("payload did not stay on the UDP path")
		}
	}
}

// TestInterface uses the installed helper and requires an interactive macOS
// administrator. One side uses a real utun, the other an isolated IP stack.
func TestInterface(t *testing.T) {
	path := os.Getenv("SCREENMESH_HELPER")
	if path == "" {
		t.Skip("set SCREENMESH_HELPER for interactive authorization")
	}
	exe, e := filepath.Abs(path)
	check(t, e)
	ctx, cancel := context.WithTimeout(context.Background(), 155*time.Second)
	defer cancel()
	agentDir := filepath.Join(filepath.Dir(exe), "../Resources")
	host, _, e := openSSH(ctx, testServer(t), agentDir)
	check(t, e)
	defer host.Close()
	priv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	self := DeviceInfo{ID: hex.EncodeToString(priv.PublicKey().Bytes()[:10]), Key: hex.EncodeToString(priv.PublicKey().Bytes()), Sharing: true, Name: "Interface test"}
	c, _, e := query(host, Message{Op: "join", Self: self}, 10*time.Second)
	check(t, e)
	c.Close()
	cmd := exec.CommandContext(ctx, exe, "join", testServer(t), "viewer test", "test", "no")
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	in, e := cmd.StdinPipe()
	check(t, e)
	check(t, cmd.Start())
	defer func() { in.Close(); cmd.Wait() }()
	fmt.Fprintf(in, "{\"op\":\"udp\",\"id\":%q}\n", self.ID)
	go func() { <-ctx.Done(); host.Close() }()
	ch, e := host.Accept()
	check(t, e)
	defer ch.Close()
	m, e := get(ch)
	check(t, e)
	check(t, put(ch, Message{Op: "ok"}))
	b := newBind()
	dev, stack, e := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(virtualHost)}, nil, mtu)
	check(t, e)
	d, e := startTunnel(dev, b, priv.Bytes(), m.Self.Key, "host")
	check(t, e)
	defer d.Close()
	_, e = b.attach(ch, "")
	check(t, e)
	time.Sleep(time.Second)
	for _, port := range []uint16{5900, 5901, 5902} {
		a := netip.AddrPortFrom(netip.MustParseAddr(virtualHost), port)
		z := netip.AddrPortFrom(netip.MustParseAddr(virtualViewer), port)
		c, e := stack.ListenUDPAddrPort(a)
		check(t, e)
		defer c.Close()
		s, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(z))
		check(t, e)
		defer s.Close()
		c.SetDeadline(time.Now().Add(6 * time.Second))
		s.SetDeadline(time.Now().Add(6 * time.Second))
		_, e = s.WriteToUDP([]byte("hello"), net.UDPAddrFromAddrPort(a))
		check(t, e)
		buf := make([]byte, 20)
		n, r, e := c.ReadFrom(buf)
		check(t, e)
		_, e = c.WriteTo(buf[:n], r)
		check(t, e)
		n, _, e = s.ReadFrom(buf)
		check(t, e)
		if string(buf[:n]) != "hello" {
			t.Fatal("bad data")
		}
		t.Log("utun passed", port)
	}
}

func testServer(t *testing.T) string {
	t.Helper()
	s := os.Getenv("SCREENMESH_SSH")
	if s == "" {
		t.Skip("set SCREENMESH_SSH to the Linux SSH target for this test")
	}
	return s
}
