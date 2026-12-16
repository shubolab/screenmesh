//go:build darwin || windows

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
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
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
	if !a.self.accepts(m.Self, m.Op) {
		put(c, Message{Error: "连接协议与设备系统不匹配"})
		return
	}
	if !a.allow.Load() || !a.sharing.Load() {
		put(c, Message{Error: "对方未开启被控"})
		return
	}
	var tcpPeer string
	if m.Op == "tcp" || m.Op == "rdp" {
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
	if m.Op == "udp" || m.Op == "stream" {
		a.incomingUDP(ctx, c, m)
		return
	}
	local, e := net.DialTimeout("tcp4", a.self.desktopAddress(), 3*time.Second)
	if e != nil {
		put(c, Message{Error: "无法打开对方远程桌面服务，请检查系统设置"})
		return
	}
	defer local.Close()
	if put(c, Message{Op: "ok"}) != nil {
		return
	}
	emit("route", desktopRoute(m.Op))
	copyBoth(c, local)
}
func desktopRoute(op string) string {
	if op == "rdp" {
		return "Windows RDP · TCP / SSH"
	}
	return "屏幕共享 · TCP / SSH"
}
func (a *endpoint) connect(cmd command, devices []DeviceInfo) {
	ctx, gen := a.begin(false, "")
	if ctx == nil {
		emit("error", "已有会话，请先停止转发")
		return
	}
	emit("outgoing", cmd.ID)
	var target DeviceInfo
	for _, d := range devices {
		if d.ID == cmd.ID {
			target = d
			break
		}
	}
	switch {
	case target.ID == "" || !target.Sharing:
		emit("error", "设备已离线或未开启被控，请刷新后重试")
	case !target.accepts(a.self, cmd.Op):
		emit("error", "连接协议与设备系统不匹配")
	case cmd.Op == "udp" && (!a.self.High || !target.High || !target.Fresh):
		emit("error", "双方需使用支持高性能模式的新版 Mac 客户端")
	case cmd.Op == "stream" && !target.Stream:
		emit("error", "请更新对方客户端或选择兼容转发")
	default:
		go a.forward(ctx, gen, cmd)
		return
	}
	a.end(gen)
}
func (a *endpoint) forward(ctx context.Context, gen int, cmd command) {
	defer a.end(gen)
	if cmd.Op == "udp" || cmd.Op == "stream" {
		a.outgoingUDP(ctx, cmd)
		return
	}
	bind := "127.0.0.1:0"
	event := "open"
	if cmd.Op == "rdp" {
		event = "openRDP"
		if runtime.GOOS == "windows" {
			bind = "127.0.0.2:0"
		}
	}
	ln, e := net.Listen("tcp4", bind)
	if e != nil {
		emit("error", e.Error())
		return
	}
	defer ln.Close()
	cancel := context.AfterFunc(ctx, func() { ln.Close() })
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	emit("route", desktopRoute(cmd.Op))
	emit(event, ln.Addr().String())
	a.serveProxy(ctx, ln, cmd)
}

func (a *endpoint) serveProxy(ctx context.Context, ln net.Listener, cmd command) {
	_ = serveDesktop(ctx, ln, func(ctx context.Context) (net.Conn, error) {
		c, response, e := queryContext(ctx, a.session, Message{Op: cmd.Op, Dest: cmd.ID}, 9*time.Second)
		if e == nil && (response.Op != "ok" || response.Self.ID != cmd.ID || !response.Self.accepts(a.self, cmd.Op)) {
			c.Close()
			return nil, fmt.Errorf("对方设备或协议已改变，请刷新后重试")
		}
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
				a.sharing.Store(a.allow.Load() && checkSharing())
			case "allow":
				a.allow.Store(cmd.Allow)
				if cmd.Allow {
					a.sharing.Store(checkSharing())
				} else {
					a.sharing.Store(false)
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
			case "tcp", "rdp", "udp", "stream":
				a.connect(cmd, m.Devices)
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
	info := DeviceInfo{
		Platform: runtime.GOOS, ID: hex.EncodeToString(private.PublicKey().Bytes()[:10]),
		Key: hex.EncodeToString(private.PublicKey().Bytes()), Name: os.Args[3], Chip: os.Args[4],
		High: supportsHigh(), Stream: runtime.GOOS == "darwin", Fresh: runtime.GOOS == "darwin",
	}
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
		a.sharing.Store(allow && checkSharing())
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

const desktopLimit = 4

// An authentication dialog can hold a socket open even after a failed
// login. A new attempt must still get its own RFB connection.
func serveDesktop(parent context.Context, ln net.Listener, dial func(context.Context) (net.Conn, error)) error {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	slots := make(chan struct{}, desktopLimit)
	for {
		client, e := ln.Accept()
		if e != nil {
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			client.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer client.Close()
			remote, e := dial(ctx)
			if e != nil {
				if ctx.Err() == nil {
					emit("error", e.Error())
				}
				return
			}
			closeConnections := context.AfterFunc(ctx, func() { client.Close(); remote.SetDeadline(time.Now()); remote.Close() })
			defer closeConnections()
			copyBoth(client, remote)
		}()
	}
}
