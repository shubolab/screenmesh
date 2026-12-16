package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"golang.zx2c4.com/wireguard/tun"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

type closeStub struct{ tun.Device }

func (*closeStub) Close() error { return nil }

func TestLeaseReleaseAndRevoke(t *testing.T) {
	dir := t.TempDir()
	address := &net.UnixAddr{Name: filepath.Join(dir, "t"), Net: "unix"}
	listen, e := net.ListenUnix("unix", address)
	check(t, e)
	defer listen.Close()
	helper, e := net.DialUnix("unix", nil, address)
	check(t, e)
	defer helper.Close()
	client, e := listen.AcceptUnix()
	check(t, e)
	pool := &interfacePool{role: "host", c: client, busy: true}
	defer pool.close()
	helper.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 2; i++ {
			var b [1]byte
			if _, e := io.ReadFull(helper, b[:]); e != nil || b[0] != 0 {
				done <- io.ErrUnexpectedEOF
				return
			}
			if _, e := helper.Write([]byte{'R'}); e != nil {
				done <- e
				return
			}
		}
		_, e := helper.Read(make([]byte, 1))
		done <- e
	}()
	for i := 0; i < 2; i++ {
		pool.mu.Lock()
		if pool.c != client {
			t.Fatal("helper disappeared")
		}
		pool.busy = true
		if pool.idle != nil {
			pool.idle.Stop()
			pool.idle = nil
		}
		pool.mu.Unlock()
		lease := &leasedInterface{Device: &closeStub{}, pool: pool, control: client}
		check(t, lease.Close())
		check(t, lease.Close())
		if pool.c != client || pool.busy || pool.idle == nil {
			t.Fatal("helper was not returned to idle")
		}
	}
	pool.releaseIdle()
	if e := <-done; e != io.EOF {
		t.Fatalf("helper not revoked: %v", e)
	}
	if _, e := pool.acquire(context.Background(), "host", 0); e == nil {
		t.Fatal("stale slot accepted")
	}
}
func TestVirtualIPRotation(t *testing.T) {
	used := map[string]bool{virtualHost: true, virtualViewer: true}
	for i := 0; i < 63; i++ {
		slot := nextSlot()
		a, b := slotIPs("host", slot)
		x, y := slotIPs("viewer", slot)
		if a != y || b != x || a == b || used[a] || used[b] || net.ParseIP(a) == nil || net.ParseIP(b) == nil {
			t.Fatal("non-unique or invalid pair")
		}
		used[a], used[b] = true, true
	}
}

type sink struct{ bytes.Buffer }

func (*sink) Close() error { return nil }
func TestLiveFallbackBound(t *testing.T) {
	var out sink
	f := frameStream{ReadWriteCloser: &out, realtime: true}
	payload := make([]byte, 1300)
	for i := 0; i < 5000; i++ {
		_, e := f.sendData(payload)
		check(t, e)
	}
	if f.sent.Load() > liveWindow || f.discarded.Load() == 0 {
		t.Fatal("oversized live window")
	}
	ok, e := f.sendData(payload[:88])
	check(t, e)
	if !ok {
		t.Fatal("no input headroom")
	}
	ack := make([]byte, 9)
	ack[0] = 14
	binary.BigEndian.PutUint64(ack[1:], f.sent.Load()+1)
	f.ack(ack)
	if f.confirmed.Load() > 0 {
		t.Fatal("impossible ACK")
	}
	binary.BigEndian.PutUint64(ack[1:], f.sent.Load())
	f.ack(ack)
	ok, e = f.sendData(payload)
	check(t, e)
	if !ok {
		t.Fatal("failed to resume after ACK")
	}
}
