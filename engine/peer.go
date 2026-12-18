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
	"io"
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

// Sharing permission belongs to the app, while desktop actions belong only
// to the current SSH session. A change during backoff must apply before join.
type peerInput struct {
	allow   atomic.Bool
	mu      sync.Mutex
	pending pendingCommands
	changed chan struct{}
}

type pendingCommands struct {
	stop, release, refresh bool
	desktop                command
}

func newPeerInput(allow bool) *peerInput {
	in := &peerInput{changed: make(chan struct{}, 1)}
	in.allow.Store(allow)
	return in
}

func (in *peerInput) drain() pendingCommands {
	in.mu.Lock()
	defer in.mu.Unlock()
	select {
	case <-in.changed:
	default:
	}
	pending := in.pending
	in.pending = pendingCommands{}
	return pending
}

func (in *peerInput) read(r io.Reader) {
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		var c command
		if json.Unmarshal(bytes.TrimSpace(scan.Bytes()), &c) != nil {
			continue
		}
		// Coalesce repeated requests without blocking detection of stdin
		// EOF. A reconnect drains all old actions under the same lock.
		in.mu.Lock()
		switch c.Op {
		case "allow":
			in.allow.Store(c.Allow)
		case "release":
			in.pending.release = true
		case "refresh":
			in.pending.refresh = true
		case "stop":
			in.pending.stop = true
			in.pending.desktop = command{}
		case "tcp", "rdp", "udp", "stream":
			in.pending.desktop = c
		}
		select {
		case in.changed <- struct{}{}:
		default:
		}
		in.mu.Unlock()
	}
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
		emit("error", "对方不支持此通道，请改用标准模式")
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
func (a *endpoint) syncPermission(in *peerInput) {
	allow := in.allow.Load()
	if a.allow.Swap(allow) == allow {
		return
	}
	if allow {
		a.sharing.Store(checkSharing())
		return
	}
	a.sharing.Store(false)
	a.mu.Lock()
	incoming := a.incoming
	a.mu.Unlock()
	if incoming {
		a.end(0)
	}
	go a.pool.releaseIdle()
}

// Only an explicit rejection from the relay is terminal. A transport error
// during join or the first list still warrants another connection attempt.
func (a *endpoint) loop(ctx context.Context, in *peerInput) (online bool, rejected error) {
	// Never replay a desktop action from the previous connection.
	in.drain()
	a.syncPermission(in)
	a.self.Managed = managedDesktop()
	a.self.Sharing = a.sharing.Load() && in.allow.Load()
	intro, response, e := queryContext(ctx, a.session, Message{Op: "join", Self: a.self}, 8*time.Second)
	if e != nil {
		if response.Error != "" {
			return false, e
		}
		return false, nil
	}
	intro.Close()
	defer func() {
		a.allow.Store(false)
		a.end(0)
	}()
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
		a.syncPermission(in)
		self := a.self
		self.Managed = managedDesktop()
		self.Sharing = a.allow.Load() && a.sharing.Load()
		start := time.Now()
		c, m, e := queryContext(ctx, a.session, Message{Op: "list", Self: self}, 6*time.Second)
		if e != nil {
			return online, nil
		}
		c.Close()
		online = true
		emit("online", map[string]any{"devices": m.Devices, "delay": time.Since(start).Milliseconds(), "sharing": a.sharing.Load(), "managed": self.Managed})
		select {
		case <-ctx.Done():
			return online, nil
		case <-a.session.CloseChan():
			return online, nil
		case <-ticker.C:
		case <-in.changed:
			pending := in.drain()
			if pending.stop {
				a.end(0)
			}
			if pending.release {
				go a.pool.releaseIdle()
			}
			if pending.refresh {
				a.sharing.Store(a.allow.Load() && checkSharing())
			}
			if pending.desktop.Op != "" {
				a.connect(pending.desktop, m.Devices)
			}
		}
	}
}
func main() {
	if os.Getenv("SCREENMESH_ASKPASS") == "1" {
		askpass()
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "check-update" {
		_ = json.NewEncoder(os.Stdout).Encode(checkUpdate(os.Args[2], nil))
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
	in := newPeerInput(os.Args[5] == "yes")
	go func() {
		defer cancel()
		in.read(os.Stdin)
	}()
	private, _ := ecdh.X25519().GenerateKey(rand.Reader)
	info := DeviceInfo{
		Platform: runtime.GOOS, ID: hex.EncodeToString(private.PublicKey().Bytes()[:10]),
		Key: hex.EncodeToString(private.PublicKey().Bytes()), Name: os.Args[3], Chip: os.Args[4],
		High: supportsHigh(), Stream: runtime.GOOS == "darwin", Fresh: runtime.GOOS == "darwin",
	}
	auto := os.Getenv("SCREENMESH_AUTO_CONNECT") == "1"
	err := runPeer(ctx, auto, func(retry bool) (bool, error) {
		session, host, err := dialSSH(ctx, os.Args[2], dir, retry)
		if err != nil {
			return false, err
		}
		defer session.Close()
		// Keep the device identity, but never carry a desktop forwarding
		// session or a privileged helper across an SSH reconnect.
		a := &endpoint{pool: new(interfacePool), session: session, self: info, private: private.Bytes(), host: host}
		defer a.pool.close()
		online, rejected := a.loop(ctx, in)
		if retry && rejected != nil && rejected.Error() == "该设备已在线" {
			// The relay may still be cleaning up the old connection.
			return false, nil
		}
		return online, rejected
	})
	if err != nil && ctx.Err() == nil {
		emit("error", err.Error())
	}
}

func runPeer(ctx context.Context, auto bool, connect func(retry bool) (online bool, err error)) error {
	attempt := 0
	for ctx.Err() == nil {
		online, err := connect(attempt > 0)
		if ctx.Err() != nil {
			break
		}
		// Report invalid settings and login failures immediately. A manual
		// first connection also reports SSH transport errors to the user.
		if err != nil && (err != errSSHUnavailable || attempt == 0 && !auto) {
			return err
		}
		if online {
			// A new SSH process alone is not proof of relay recovery.
			attempt = 0
		}
		attempt++
		delay := min(3<<min(attempt-1, 4), 30)
		emit("reconnect", map[string]int{"attempt": attempt, "delay": delay})
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Duration(delay) * time.Second):
		}
	}
	return nil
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
