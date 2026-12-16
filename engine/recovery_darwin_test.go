package main

import (
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestCandidate(t *testing.T) {
	for _, s := range []string{"[::1]:50000", "[fe80::7]:50000", "[fd01:2::6]:65526", "[ff02::1]:5353", "[::ffff:127.0.0.1]:65526", "[2001:db8:1234::7]:65526", "[2606:1234::1]:22", "127.0.0.1:5900"} {
		if good6(netip.MustParseAddrPort(s)) {
			t.Fatal("invalid UDP candidate", s)
		}
	}
}

// Validate the transport change on already established channels. Only
// the local test relay's UDP socket is interrupted and re-created.
func TestPathRecovery(t *testing.T) {
	var r router
	if err := r.start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	addr := r.udp.LocalAddr().(*net.UDPAddr)
	defer r.udp.Close()
	appA, routerA := net.Pipe()
	appB, routerB := net.Pipe()
	defer appA.Close()
	defer appB.Close()
	go r.attach(0, routerA)
	go r.attach(1, routerB)
	a, b := newBind(), newBind()
	la, err := a.attach(appA, addr.String())
	if err != nil {
		t.Fatal(err)
	}
	lb, err := b.attach(appB, addr.String())
	if err != nil {
		t.Fatal(err)
	}
	await := func(family int32, limit time.Duration) {
		t.Helper()
		end := time.Now().Add(limit)
		for la.family() != family || lb.family() != family || int32(r.state(0)) != family || int32(r.state(1)) != family {
			if time.Now().After(end) {
				t.Fatalf("expected family %d, got %d/%d", family, la.family(), lb.family())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	send := func(from *link, to *tunnelBind, n byte) {
		t.Helper()
		var payload [64]byte
		payload[0] = 4
		payload[63] = n
		if err := from.send(payload[:]); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-to.received:
			if len(got) != 64 || got[63] != n {
				t.Fatal("wrong packet")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("lost packet")
		}
	}
	await(4, 4*time.Second)
	send(la, b, 1)
	send(lb, a, 2)
	r.udp.Close()
	await(0, 10*time.Second)
	send(la, b, 3)
	send(lb, a, 4)
	// Keep r.udp immutable. A fresh router serves the recovered socket and
	// shares the live peers with the control channel.
	var back router
	back.sides[0].Store(r.sides[0].Load())
	back.sides[1].Store(r.sides[1].Load())
	if err := back.start(addr.String()); err != nil {
		t.Fatal(err)
	}
	defer back.udp.Close()
	await(4, 5*time.Second)
	send(la, b, 5)
	send(lb, a, 6)
	for _, l := range []*link{la, lb} {
		if l.udpTx.Load() != 128 || l.udpRx.Load() != 128 || l.sshTx.Load() != 64 || l.sshRx.Load() != 64 {
			t.Fatal("unexpected route counters")
		}
	}
}
