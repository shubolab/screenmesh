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
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type command struct {
	Op, ID string
	Allow  bool
}
type endpoint struct {
	session     *yamux.Session
	self        DeviceInfo
	private     []byte
	host        string
	allow       atomic.Bool
	sharing     atomic.Bool
	mu          sync.Mutex
	stop        context.CancelFunc
	generation  int
	incoming    bool
	active      context.Context
	tcpPeer     string
	connections int
	pool        *interfacePool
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
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var hdr [12]byte
	_, e = io.ReadFull(c, hdr[:])
	return e == nil && bytes.HasPrefix(hdr[:], []byte("RFB "))
}
func managedDesktop() bool {
	d, e := os.ReadFile("/Library/Application Support/Apple/Remote Desktop/RemoteManagement.launchd")
	return e == nil && string(bytes.TrimSpace(d)) == "enabled"
}
func (a *endpoint) begin(incoming bool, tcpPeer string) (context.Context, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if incoming && !a.allow.Load() {
		return nil, 0
	}
	if a.stop != nil {
		// macOS can initiate another login while the previous negotiation
		// is still open. Share the session only for the same TCP viewer.
		if incoming && a.incoming && tcpPeer != "" && tcpPeer == a.tcpPeer && a.connections < desktopLimit {
			a.connections++
			return a.active, a.generation
		}
		return nil, 0
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	a.active = ctx
	a.tcpPeer = tcpPeer
	a.connections = 1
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
	if gen != 0 && a.connections > 1 {
		a.connections--
		return
	}
	a.stop()
	a.active = nil
	a.connections = 0
	a.tcpPeer = ""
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
	var tcpPeer string
	if m.Op == "tcp" {
		tcpPeer = m.Self.ID
	}
	ctx, gen := a.begin(true, tcpPeer)
	if ctx == nil {
		put(c, Message{Error: "对方正在连接其他设备"})
		return
	}
	defer a.end(gen)
	c.SetDeadline(time.Time{})
	cancel := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()); c.Close() })
	defer cancel()
	emit("incoming", m.Self.Name)
	if m.Op == "stream" {
		a.runUDP(ctx, nil, c, m, "host")
		return
	}
	if m.Op == "udp" {
		if !m.Self.High || !m.Self.Fresh || m.Slot == 0 || m.Slot > 63 {
			put(c, Message{Error: "请将主控端更新到新版 ScreenMesh，或改用兼容转发"})
			return
		}
		if !a.self.High {
			put(c, Message{Error: "对方不支持苹果高性能模式，请使用标准模式"})
			return
		}
		t, e := a.pool.acquire(ctx, "host", m.Slot)
		if e != nil {
			emit("error", e.Error())
			put(c, Message{Error: "对方取消了授权或接口创建失败"})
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
func (a *endpoint) connect(cmd command) {
	ctx, gen := a.begin(false, "")
	if ctx == nil {
		return
	}
	defer a.end(gen)
	emit("outgoing", cmd.ID)
	if cmd.Op == "udp" || cmd.Op == "stream" {
		var slot byte
		var t tun.Device
		var e error
		wait := 12 * time.Second
		if cmd.Op == "udp" {
			slot = nextSlot()
			t, e = a.pool.acquire(ctx, "viewer", slot)
			if e != nil {
				if ctx.Err() == nil {
					emit("error", e.Error())
				}
				return
			}
			wait = 145 * time.Second
			emit("route", "等待对方授权")
		} else {
			emit("route", "正在协商 UDP 通道")
		}
		c, m, e := queryContext(ctx, a.session, Message{Op: cmd.Op, Dest: cmd.ID, Slot: slot}, wait)
		if e != nil {
			if t != nil {
				t.Close()
			}
			if ctx.Err() == nil {
				emit("error", e.Error())
			}
			return
		}
		defer c.Close()
		if slot != 0 && m.Slot != slot {
			t.Close()
			emit("error", "对方版本不兼容，请将两端都更新到 0.4.1")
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
	_ = serveDesktop(ctx, ln, func(ctx context.Context) (net.Conn, error) {
		c, _, e := queryContext(ctx, a.session, Message{Op: "tcp", Dest: cmd.ID}, 9*time.Second)
		return c, e
	})
}
func (a *endpoint) loop(ctx context.Context, commands <-chan command) error {
	a.self.Managed = managedDesktop()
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
		self.Managed = managedDesktop()
		self.Sharing = a.allow.Load() && a.sharing.Load()
		start := time.Now()
		c, m, e := query(a.session, Message{Op: "list", Self: self}, 6*time.Second)
		if e != nil {
			return e
		}
		c.Close()
		emit("online", map[string]any{"devices": m.Devices, "delay": time.Since(start).Milliseconds(), "sharing": a.sharing.Load(), "managed": self.Managed})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.session.CloseChan():
			return net.ErrClosed
		case <-ticker.C:
		case cmd := <-commands:
			switch cmd.Op {
			case "release":
				go a.pool.releaseIdle()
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
					go a.pool.releaseIdle()
				}
			case "stop":
				a.end(0)
			case "tcp", "udp", "stream":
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
	info := DeviceInfo{ID: hex.EncodeToString(private.PublicKey().Bytes()[:10]), Key: hex.EncodeToString(private.PublicKey().Bytes()), Name: os.Args[3], Chip: os.Args[4], High: supportsHigh(), Stream: true, Fresh: true}
	allow := os.Args[5] == "yes"
	first := true
	for ctx.Err() == nil {
		session, host, e := openSSH(ctx, os.Args[2], dir)
		if e != nil {
			emit("error", e.Error())
			return
		}
		// A reconnect gets a new SSH session. Never carry an idle helper
		// across this boundary, even when the SSH target stays the same.
		a := &endpoint{pool: new(interfacePool), session: session, self: info, private: private.Bytes(), host: host}
		a.sharing.Store(checkSharing())
		a.allow.Store(allow)
		err := a.loop(ctx, commands)
		a.pool.close()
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
