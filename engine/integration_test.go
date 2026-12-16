//go:build darwin

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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
	r := router{realtime: true}
	check(t, r.start("127.0.0.1:0"))
	defer r.udp.Close()
	go r.attach(0, a)
	go r.attach(1, b)
	testRoutes(t, h, v, 0, r.udp.LocalAddr().String(), true)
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
		m, _, e := query(c, Message{Op: "join", Self: DeviceInfo{ID: strings.Repeat(strconv.Itoa(i+1), 20), Name: "tunnel test", Sharing: true, Fresh: true}}, 5*time.Second)
		check(t, e)
		m.Close()
	}
	// Exercise two successive calls on the same SSH connections without
	// needing admin access. TestInterface covers the macOS utun helper.
	first, second := nextSlot(), nextSlot()
	if first == second || first == 0 || second == 0 {
		t.Fatal("expected two distinct virtual address pairs")
	}
	for _, slot := range []byte{first, second} {
		if !t.Run(fmt.Sprintf("slot-%d", slot), func(t *testing.T) {
			testSSHCall(t, a, b, host, slot)
		}) {
			return
		}
	}
}

func testSSHCall(t *testing.T, a, b *yamux.Session, host string, slot byte) {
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
	v, m, e := query(b, Message{Op: "udp", Dest: strings.Repeat("1", 20), Slot: slot}, 8*time.Second)
	check(t, e)
	// Tear down the virtual devices before closing their underlying SSH
	// streams so shutdown packets have a live transport.
	t.Cleanup(func() { v.Close() })
	got := <-accepted
	check(t, got.e)
	t.Cleanup(func() { got.c.Close() })
	if m.Slot != slot || got.m.Slot != slot {
		t.Fatal("relay changed the virtual address pair")
	}
	if m.Port != got.m.Port || m.Port == 0 {
		t.Fatal("UDP port negotiation failed")
	}
	t.Log("SSH negotiated UDP relay port", m.Port)
	if os.Getenv("SCREENMESH_FALLBACK") == "1" {
		testRoutes(t, got.c, v, slot, "", false)
	} else {
		testRoutes(t, got.c, v, slot, net.JoinHostPort(host, strconv.Itoa(m.Port)), os.Getenv("SCREENMESH_DIRECT") == "1", m.IPv6)
	}
}
func testRoutes(t *testing.T, h, v net.Conn, slot byte, ep string, direct bool, v6 ...string) {
	virtualHost, virtualViewer := slotIPs("host", slot)
	bh, bv := newBind(), newBind()
	bh.realtime = true
	bv.realtime = true
	lh, e := bh.attach(h, ep, v6...)
	check(t, e)
	lv, e := bv.attach(v, ep, v6...)
	check(t, e)
	// Wait for the confirmed route, not for a fixed one-second delay.
	// No payload is sent or counted until path negotiation has finished.
	start := time.Now()
	for direct && (!lh.direct() || !lv.direct()) && time.Since(start) < 6*time.Second {
		time.Sleep(25 * time.Millisecond)
	}
	t.Logf("native relay UDP host=%v viewer=%v after %v", lh.direct(), lv.direct(), time.Since(start).Round(time.Millisecond))
	if direct && (!lh.direct() || !lv.direct()) {
		t.Fatal("native UDP required")
	}
	ka, _ := ecdh.X25519().GenerateKey(rand.Reader)
	kb, _ := ecdh.X25519().GenerateKey(rand.Reader)
	setup := func(name string, b *tunnelBind) *netstack.Net {
		own, _ := slotIPs(name, slot)
		dev, stack, e := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(own)}, nil, mtu)
		check(t, e)
		from, to := ka, kb
		if name == "viewer" {
			from, to = kb, ka
		}
		d, e := startTunnelSlot(dev, b, from.Bytes(), hex.EncodeToString(to.PublicKey().Bytes()), name, slot)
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
		if ep == "" && (leg.udpTx.Load() != 0 || leg.udpRx.Load() != 0 || leg.sshTx.Load() < 100000 || leg.sshRx.Load() < 100000) {
			t.Fatal("forced fallback failed")
		}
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
	host, relayHost, e := openSSH(ctx, testServer(t), agentDir)
	check(t, e)
	defer host.Close()
	priv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	self := DeviceInfo{ID: hex.EncodeToString(priv.PublicKey().Bytes()[:10]), Key: hex.EncodeToString(priv.PublicKey().Bytes()), Sharing: true, Name: "Interface test", Fresh: true, High: true}
	c, _, e := query(host, Message{Op: "join", Self: self}, 10*time.Second)
	check(t, e)
	c.Close()
	cmd := exec.CommandContext(ctx, exe, "join", testServer(t), "viewer test", "test", "no")
	output, e := cmd.StdoutPipe()
	check(t, e)
	cmd.Stderr = os.Stderr
	in, e := cmd.StdinPipe()
	check(t, e)
	check(t, cmd.Start())
	scanned := make(chan struct{})
	defer func() { in.Close(); <-scanned; cmd.Wait() }()
	released := make(chan bool, 2)
	ended := make(chan struct{}, 2)
	reused := make(chan bool, 2)
	requested := make(chan bool, 2)
	opened := make(chan string, 1)
	go func() {
		defer close(scanned)
		defer close(released)
		scan := bufio.NewScanner(output)
		defer close(opened)
		for scan.Scan() {
			var event struct {
				Event string
				Value json.RawMessage
			}
			if json.Unmarshal(scan.Bytes(), &event) != nil {
				t.Log(scan.Text())
				continue
			}
			if event.Event == "online" {
				continue
			}
			t.Log(event.Event, string(event.Value))
			if event.Event == "error" {
				host.Close()
				return
			}
			if event.Event == "lease" {
				released <- string(event.Value) == "true"
			}
			if event.Event == "ended" {
				ended <- struct{}{}
			}
			if event.Event == "route" && strings.Contains(string(event.Value), "申请临时网卡授权") {
				requested <- true
				if len(requested) > 1 {
					t.Error("second authorization requested")
					host.Close()
					return
				}
			}
			if event.Event == "route" && strings.Contains(string(event.Value), "复用") {
				reused <- true
			}
			if event.Event == "open" {
				opened <- string(event.Value)
			}
		}
	}()
	go func() { <-ctx.Done(); host.Close() }()
	previous := byte(0)
	for attempt := 1; attempt <= 2; attempt++ {
		fmt.Fprintf(in, "{\"op\":\"udp\",\"id\":%q}\n", self.ID)
		func() {
			ch, e := host.Accept()
			check(t, e)
			defer ch.Close()
			m, e := get(ch)
			check(t, e)
			if m.Slot == 0 || m.Slot == previous {
				t.Fatal("stale virtual address")
			}
			previous = m.Slot
			virtualHost, virtualViewer := slotIPs("host", m.Slot)
			check(t, put(ch, Message{Op: "ok", Slot: m.Slot}))
			b := newBind()
			b.realtime = true
			dev, stack, e := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(virtualHost)}, nil, mtu)
			check(t, e)
			d, e := startTunnelSlot(dev, b, priv.Bytes(), m.Self.Key, "host", m.Slot)
			check(t, e)
			defer d.Close()
			listener, e := stack.ListenTCPAddrPort(netip.MustParseAddrPort(virtualHost + ":5900"))
			check(t, e)
			defer listener.Close()
			greeting := make(chan error, 1)
			go func() {
				c, e := listener.Accept()
				if e != nil {
					greeting <- e
					return
				}
				defer c.Close()
				service, e := net.DialTimeout("tcp4", "127.0.0.1:5900", 3*time.Second)
				if e != nil {
					greeting <- e
					return
				}
				defer service.Close()
				service.SetDeadline(time.Now().Add(4 * time.Second))
				var banner [12]byte
				_, e = io.ReadFull(service, banner[:])
				if e == nil {
					_, e = c.Write(banner[:])
				}
				greeting <- e
			}()
			_, e = b.attach(ch, net.JoinHostPort(relayHost, strconv.Itoa(m.Port)), m.IPv6)
			check(t, e)
			select {
			case s := <-opened:
				if s != strconv.Quote(virtualHost) {
					t.Fatalf("unexpected open event: %s", s)
				}
			case <-time.After(13 * time.Second):
				t.Fatal("no desktop greeting over utun")
			}
			check(t, <-greeting)
			t.Log("real RFB greeting verified over utun")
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
		}()
		select {
		case idle := <-released:
			if !idle {
				t.Fatal("helper exited early")
			}
		case <-time.After(8 * time.Second):
			t.Fatal("control connection lost on release")
		}
		select {
		case <-ended:
		case <-time.After(8 * time.Second):
			t.Fatal("session did not end")
		}
	}
	if len(requested) != 1 || len(reused) != 1 {
		t.Fatal("authorization was not reused exactly once")
	}
	fmt.Fprintln(in, `{"op":"release"}`)
	select {
	case idle, ok := <-released:
		if idle || !ok {
			t.Fatal("expected explicit authorization release")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("helper did not release")
	}
	t.Log("two different virtual addresses, one helper launch and one reuse")
}

func testServer(t *testing.T) string {
	t.Helper()
	s := os.Getenv("SCREENMESH_SSH")
	if s == "" {
		t.Skip("set SCREENMESH_SSH to the Linux SSH target for this test")
	}
	return s
}
