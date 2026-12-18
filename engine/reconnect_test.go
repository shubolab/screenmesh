//go:build darwin || windows

package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/yamux"
)

func TestReconnectBackoffAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		denied := sshLog("Permission denied (publickey).").failure(255)
		var calls int
		prev := time.Now()
		// Successful discovery resets the interval. An interrupted first
		// list during recovery must not reset the interval or stop retries.
		want := []time.Duration{0, 3, 6, 12, 24, 30, 30, 3}
		err := runPeer(t.Context(), false, func(retry bool) (bool, error) {
			if calls >= len(want) || retry != (calls != 0) || time.Since(prev) != want[calls]*time.Second {
				t.Fatalf("dial %d, retry=%v, elapsed=%v", calls+1, retry, time.Since(prev))
			}
			prev = time.Now()
			calls++
			switch calls {
			case 1, 7:
				return true, nil
			case 4:
				return false, nil
			case 8:
				return false, denied
			}
			return false, errSSHUnavailable
		})
		if calls != len(want) || err != denied {
			t.Fatalf("unexpected result after %d attempts: %v", calls, err)
		}
	})
}

// Exercise the real join/list protocol, including a server which still
// acknowledges streams but fails to answer the discovery request.
func TestReconnectUnresponsiveRelay(t *testing.T) {
	local, remote := net.Pipe()
	session, err := yamux.Client(local, muxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	relay, err := yamux.Server(remote, muxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	in := newPeerInput(true)
	in.read(strings.NewReader("{\"op\":\"tcp\"}\n{\"op\":\"allow\",\"allow\":false}\n"))
	a := &endpoint{session: session, self: DeviceInfo{ID: "stable"}}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		online, rejected := a.loop(t.Context(), in)
		if online || rejected != nil {
			t.Errorf("interrupted first list: online=%v, rejected=%v", online, rejected)
		}
	}()
	for _, op := range []string{"join", "list"} {
		c, err := relay.Accept()
		if err != nil {
			t.Fatal(err)
		}
		m, err := get(c)
		if err != nil || m.Op != op || m.Self.ID != "stable" || m.Self.Sharing {
			t.Fatalf("unexpected %s request: %+v, %v", op, m, err)
		}
		if op == "join" {
			if err := put(c, Message{Op: "ok"}); err != nil {
				t.Fatal(err)
			}
			c.Close()
		}
	}
	select {
	case <-finished:
		if in.drain() != (pendingCommands{}) || a.allow.Load() {
			t.Fatal("desktop action or stale sharing permission survived reconnect")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("unresponsive relay was not detected")
	}
}

func TestAutoConnectAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := newPeerInput(false)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		dial := func(retry bool) (bool, error) {
			calls++
			return false, errSSHUnavailable
		}
		if err := runPeer(ctx, false, dial); err != errSSHUnavailable || calls != 1 {
			t.Fatalf("manual first failure: %v (%d calls)", err, calls)
		}
		start := time.Now()
		calls = 0
		time.AfterFunc(4*time.Second, func() {
			// Even a full inbox cannot prevent EOF from canceling a retry.
			in.read(strings.NewReader("{\"op\":\"tcp\"}\n{\"op\":\"allow\",\"allow\":true}\n" +
				strings.Repeat("{\"op\":\"refresh\"}\n", 30) +
				"{\"op\":\"stop\"}\n{\"op\":\"allow\",\"allow\":false}\n"))
			cancel()
		})
		if err := runPeer(ctx, true, dial); err != nil || calls != 2 || time.Since(start) != 4*time.Second {
			t.Fatalf("automatic retry: %v (%d calls, elapsed %v)", err, calls, time.Since(start))
		}
		if in.allow.Load() {
			t.Fatal("permission revoked while reconnecting was lost")
		}
		if pending := in.drain(); !pending.stop || pending.desktop.Op != "" {
			t.Fatal("a pending desktop request survived stop")
		}
	})
}

func TestSSHFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		stderr string
		exit   int
		retry  bool
	}{
		{"Connection reset by peer", 255, true},
		{"Connection timed out", 255, true},
		{"Could not resolve hostname", 255, true},
		{"Permission denied (publickey,password).", 255, false},
		{"Host key verification failed.", 255, false},
		{"Too many authentication failures", 255, false},
		{"", 31, false},
		{"", 1, false},
	} {
		var log sshLog
		log.Write([]byte(strings.Repeat("banner", 1024)))
		log.Write([]byte(tc.stderr))
		if err := log.failure(tc.exit); len(log) > 4096 || (err == errSSHUnavailable) != tc.retry {
			t.Errorf("%q (exit %d): %v", tc.stderr, tc.exit, err)
		}
	}
}
