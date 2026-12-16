package main

import (
	"encoding/binary"
	"testing"
)

func TestAddress(t *testing.T) {
	for _, s := range []string{"homelab", "user@relay.example.com:2222", "ssh://dev@192.168.0.2:22", "another-linux"} {
		args, e := sshArgs(s)
		if e != nil || len(args) < 2 || args[len(args)-2] != "--" {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range []string{"", "-p22", "a;echo", "a$(echo)", "foo:123456", "foo:0", "foo:65536", "foo bar", "x@y@z", "user@-test", "root@host/path"} {
		if _, e := sshArgs(s); e == nil {
			t.Errorf("accepted %q", s)
		}
	}
}
func TestRestrictedVirtualNetwork(t *testing.T) {
	src := [4]byte{10, 239, 85, 2}
	dst := [4]byte{10, 239, 85, 1}
	packet := make([]byte, 40)
	packet[0] = 0x45
	packet[9] = 6
	packet[33] = 2
	copy(packet[12:], src[:])
	copy(packet[16:], dst[:])
	binary.BigEndian.PutUint16(packet[20:], 52000)
	for _, port := range []uint16{22, 80, 443, 5900, 5901, 5902, 5903, 65535} {
		binary.BigEndian.PutUint16(packet[22:], port)
		packet[9] = 6
		if allowed(packet, src, dst, true) != (port == 5900) {
			t.Fatalf("TCP %d", port)
		}
		packet[9] = 17
		if allowed(packet, src, dst, true) != (port >= 5900 && port <= 5902) {
			t.Fatalf("UDP %d", port)
		}
	}
	binary.BigEndian.PutUint16(packet[22:], 5900)
	packet[19] = 99
	if allowed(packet, src, dst, true) {
		t.Fatal("wrong destination")
	}
}

func TestSinglePeerRetries(t *testing.T) {
	a := new(endpoint)
	a.allow.Store(true)
	ctx, gen := a.begin(true, "one")
	retry, gen2 := a.begin(true, "one")
	if gen != gen2 || ctx == nil || ctx != retry {
		t.Fatal("parallel connection to the same host failed")
	}
	for _, other := range []string{"two", ""} {
		if otherCtx, _ := a.begin(true, other); otherCtx != nil {
			t.Fatal("allowed another peer or mode during active session")
		}
	}
	a.end(gen)
	if ctx.Err() != nil {
		t.Fatal("first close interrupted the retry")
	}
	a.end(gen2)
	if ctx.Err() == nil {
		t.Fatal("session was not released")
	}
	ctx, gen = a.begin(true, "next")
	a.begin(true, "next")
	a.end(0)
	if ctx.Err() == nil {
		t.Fatal("stop failed to cancel pending sockets")
	}
	current, _ := a.begin(false, "")
	a.end(gen)
	if current.Err() != nil {
		t.Fatal("stale close affected a different call")
	}
	a.end(0)
}
