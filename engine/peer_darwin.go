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
	"golang.zx2c4.com/wireguard/tun"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

type command struct {
	Op, ID string
	Allow  bool
}
type endpoint struct {
	session    *yamux.Session
	self       DeviceInfo
	private    []byte
	host       string
	allow      atomic.Bool
	sharing    atomic.Bool
	mu         sync.Mutex
	stop       context.CancelFunc
	generation int
	incoming   bool
}

var printMu sync.Mutex

func emit(kind string, value any) {
	b, _ := json.Marshal(map[string]any{"event": kind, "value": value})
	printMu.Lock()
	defer printMu.Unlock()
	fmt.Println(string(b))
}
func checkSharing() bool {
	c, e := net.DialTimeout("tcp4", "127.0.0.1:5900", time.Second)
	if e != nil {
		return false
	}
	c.Close()
	return true
}
func (a *endpoint) begin(incoming bool) (context.Context, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		return nil, 0
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	a.generation++
	a.incoming = incoming
	return ctx, a.generation
}
func (a *endpoint) end(gen int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop == nil || gen != 0 && gen != a.generation {
		return
	}
	a.stop()
	a.stop = nil
	a.incoming = false
	emit("ended", true)
}
func (a *endpoint) incomingConn(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	m, e := get(c)
	if e != nil {
		return
	}
	if !a.allow.Load() || !a.sharing.Load() {
		put(c, Message{Error: "对方未开启被控"})
		return
	}
	ctx, gen := a.begin(true)
	if ctx == nil {
		put(c, Message{Error: "对方正在连接其他设备"})
		return
	}
	defer a.end(gen)
	c.SetDeadline(time.Time{})
	cancel := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()); c.Close() })
	defer cancel()
	emit("incoming", m.Self.Name)
	if m.Op == "udp" {
		t, e := requestInterface(ctx, "host")
		if e != nil {
			emit("error", e.Error())
			put(c, Message{Error: "对方取消了授权或接口创建失败"})
			return
		}
		if put(c, Message{Op: "ok"}) != nil {
			t.Close()
			return
		}
		a.runUDP(ctx, t, c, m, "host")
		return
	}
	if m.Op != "tcp" {
		return
	}
	local, e := net.DialTimeout("tcp4", "127.0.0.1:5900", 3*time.Second)
	if e != nil {
		put(c, Message{Error: "无法打开对方屏幕共享服务"})
		return
	}
	defer local.Close()
	if put(c, Message{Op: "ok"}) != nil {
		return
	}
	emit("route", "兼容转发 · SSH")
	copyBoth(c, local)
}
func (a *endpoint) runUDP(ctx context.Context, t tun.Device, c net.Conn, m Message, role string) {
	b := newBind()
	d, e := startTunnel(t, b, a.private, m.Self.Key, role)
	if e != nil {
		emit("error", e.Error())
		return
	}
	defer d.Close()
	l, e := b.attach(c, net.JoinHostPort(a.host, strconv.Itoa(m.Port)))
	if e != nil {
		emit("error", e.Error())
		return
	}
	if role == "viewer" {
		emit("open", virtualHost)
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	last := ""
	for {
		route := "UDP · 本端使用 SSH 备用通道"
		if l.direct() {
			route = "UDP · 本端直达中转机"
		}
		if route != last {
			emit("route", route)
			last = route
		}
		select {
		case <-ctx.Done():
			return
		case <-l.stop:
			return
		case <-ticker.C:
		}
	}
}
func (a *endpoint) connect(cmd command) {
	ctx, gen := a.begin(false)
	if ctx == nil {
		return
	}
	defer a.end(gen)
	emit("outgoing", cmd.ID)
	if cmd.Op == "udp" {
		emit("route", "等待系统授权")
		t, e := requestInterface(ctx, "viewer")
		if e != nil {
			emit("error", e.Error())
			return
		}
		emit("route", "等待对方授权")
		c, m, e := query(a.session, Message{Op: "udp", Dest: cmd.ID}, 145*time.Second)
		if e != nil {
			t.Close()
			emit("error", e.Error())
			return
		}
		defer c.Close()
		if ctx.Err() != nil {
			t.Close()
			return
		}
		a.runUDP(ctx, t, c, m, "viewer")
		return
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		emit("error", e.Error())
		return
	}
	defer ln.Close()
	cancel := context.AfterFunc(ctx, func() { ln.Close() })
	defer cancel()
	emit("route", "兼容转发 · SSH")
	emit("open", ln.Addr().String())
	for {
		incoming, e := ln.Accept()
		if e != nil {
			return
		}
		remote, _, e := query(a.session, Message{Op: "tcp", Dest: cmd.ID}, 9*time.Second)
		if e != nil {
			incoming.Close()
			emit("error", e.Error())
			return
		}
		closeConn := context.AfterFunc(ctx, func() { incoming.Close(); remote.SetDeadline(time.Now()); remote.Close() })
		copyBoth(incoming, remote)
		closeConn()
		if ctx.Err() != nil {
			return
		}
		// Screen Sharing can make multiple successive connections, including
		// a separate negotiation connection before the desktop session.
	}
}
func (a *endpoint) loop(ctx context.Context, commands <-chan command) error {
	a.self.Sharing = a.sharing.Load() && a.allow.Load()
	intro, _, e := query(a.session, Message{Op: "join", Self: a.self}, 8*time.Second)
	if e != nil {
		return e
	}
	intro.Close()
	defer a.end(0)
	go func() {
		for {
			c, e := a.session.Accept()
			if e != nil {
				return
			}
			go a.incomingConn(c)
		}
	}()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		self := a.self
		self.Sharing = a.allow.Load() && a.sharing.Load()
		start := time.Now()
		c, m, e := query(a.session, Message{Op: "list", Self: self}, 6*time.Second)
		if e != nil {
			return e
		}
		c.Close()
		emit("online", map[string]any{"devices": m.Devices, "delay": time.Since(start).Milliseconds(), "sharing": a.sharing.Load()})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.session.CloseChan():
			return net.ErrClosed
		case <-ticker.C:
		case cmd := <-commands:
			switch cmd.Op {
			case "refresh":
				a.sharing.Store(checkSharing())
			case "allow":
				a.allow.Store(cmd.Allow)
				if cmd.Allow {
					a.sharing.Store(checkSharing())
				} else {
					a.mu.Lock()
					incoming := a.incoming
					a.mu.Unlock()
					if incoming {
						a.end(0)
					}
				}
			case "stop":
				a.end(0)
			case "tcp", "udp":
				go a.connect(cmd)
			}
		}
	}
}
func main() {
	if os.Getenv("SCREENMESH_ASKPASS") == "1" {
		askpass()
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "setup" {
		if e := privileged(os.Args[2], os.Args[3]); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 6 || os.Args[1] != "join" {
		os.Exit(1)
	}
	exe, _ := os.Executable()
	dir := filepath.Join(filepath.Dir(exe), "../Resources")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	commands := make(chan command, 10)
	go func() {
		scan := bufio.NewScanner(os.Stdin)
		for scan.Scan() {
			var c command
			if json.Unmarshal(bytes.TrimSpace(scan.Bytes()), &c) == nil {
				commands <- c
			}
		}
		cancel()
	}()
	private, _ := ecdh.X25519().GenerateKey(rand.Reader)
	info := DeviceInfo{ID: hex.EncodeToString(private.PublicKey().Bytes()[:10]), Key: hex.EncodeToString(private.PublicKey().Bytes()), Name: os.Args[3], Chip: os.Args[4]}
	allow := os.Args[5] == "yes"
	first := true
	for ctx.Err() == nil {
		session, host, e := openSSH(ctx, os.Args[2], dir)
		if e != nil {
			emit("error", e.Error())
			return
		}
		a := &endpoint{session: session, self: info, private: private.Bytes(), host: host}
		a.sharing.Store(checkSharing())
		a.allow.Store(allow)
		err := a.loop(ctx, commands)
		allow = a.allow.Load()
		session.Close()
		if ctx.Err() != nil {
			return
		}
		if first && err != nil && err.Error() == "该设备已在线" {
			emit("error", err.Error())
			return
		}
		first = false
		emit("reconnect", true)
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}
