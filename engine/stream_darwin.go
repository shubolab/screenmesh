package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"time"

	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// The standard desktop is a TCP service. Terminate its local TCP connections
// at the edges and carry the middle leg inside the encrypted UDP tunnel.
// In high-performance mode the OS owns both IP endpoints instead.
var desktop = netip.MustParseAddrPort(virtualHost + ":5900")

func acceptDesktop(ctx context.Context, ln net.Listener, stack *netstack.Net, role string) error {
	return serveDesktop(ctx, ln, func(ctx context.Context) (net.Conn, error) {
		dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var remote net.Conn
		var err error
		if role == "host" {
			remote, err = (&net.Dialer{}).DialContext(dialCtx, "tcp4", "127.0.0.1:5900")
		} else {
			remote, err = stack.DialContextTCPAddrPort(dialCtx, desktop)
		}
		if err != nil {
			return nil, fmt.Errorf("无法连接屏幕共享，请检查对方共享设置，或在设置中开启「标准模式仅用 SSH 转发」")
		}
		return remote, nil
	})
}

func routeName(family int32) string {
	switch family {
	case 6:
		return "IPv6 UDP"
	case 4:
		return "IPv4 UDP"
	case -1:
		return "检测中"
	default:
		return "SSH 备用"
	}
}

func (a *endpoint) runUDP(parent context.Context, t tun.Device, c net.Conn, m Message, role string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stopIO := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()); c.Close() })
	defer stopIO()
	pending := role == "host"
	fail := func(err error) {
		if ctx.Err() == nil {
			if pending {
				_ = put(c, Message{Error: "对方初始化 UDP 转发失败"})
			}
			emit("error", err.Error())
		}
	}
	var stack *netstack.Net
	var err error
	if t == nil {
		local, _ := ips(role)
		t, stack, err = netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr(local)}, nil, mtu)
		if err != nil {
			fail(err)
			return
		}
	}
	if stack != nil {
		m.Slot = 0
	}
	b := newBind()
	b.realtime = stack == nil
	d, err := startTunnelSlot(t, b, a.private, m.Self.Key, role, m.Slot)
	if err != nil {
		fail(err)
		return
	}
	defer d.Close()
	address, _ := slotIPs("host", m.Slot)
	var listener net.Listener
	if stack != nil {
		if role == "host" {
			listener, err = stack.ListenTCPAddrPort(desktop)
		} else {
			listener, err = net.Listen("tcp4", "127.0.0.1:0")
			if err == nil {
				address = listener.Addr().String()
			}
		}
		if err != nil {
			fail(err)
			return
		}
		defer listener.Close()
	}
	if pending {
		if put(c, Message{Op: "ok"}) != nil {
			return
		}
		pending = false
	}
	l, err := b.attach(c, net.JoinHostPort(a.host, strconv.Itoa(m.Port)), m.IPv6)
	if err != nil {
		fail(err)
		return
	}
	defer func() {
		emit("traffic", map[string]uint64{"udpTx": l.udpTx.Load(), "udpRx": l.udpRx.Load(), "sshTx": l.sshTx.Load(), "sshRx": l.sshRx.Load()})
	}()
	done := make(chan error, 1)
	if listener != nil {
		go func() { done <- acceptDesktop(ctx, listener, stack, role) }()
		defer cancel()
	}
	// Give both legs a short opportunity to finish path validation before
	// launching Screen Sharing. SSH remains usable without any UDP mapping.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	expire := time.Now().Add(950 * time.Millisecond)
	opened := false
	last := ""
	mode := "标准"
	if stack == nil {
		mode = "虚拟网卡"
	}
	for {
		if ctx.Err() != nil {
			return
		}
		own, other := l.family(), l.other.Load()
		ready := own > 0 && other > 0 || time.Now().After(expire)
		if ready && !opened {
			if stack == nil {
				name, e := t.Name()
				if e == nil {
					e = checkRoute(name, role, m.Slot)
				}
				if e != nil {
					fail(e)
					return
				}
				if role == "viewer" {
					emit("route", "正在检查对方屏幕共享服务")
					if e = probeDesktop(ctx, name, m.Slot); e != nil {
						fail(e)
						return
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-l.stop:
					return
				case <-d.Wait():
					fail(fmt.Errorf("临时网络接口已关闭，请改用标准模式"))
					return
				default:
				}
			}
			opened = true
			ticker.Reset(time.Second)
			if role == "viewer" {
				emit("open", address)
			}
		}
		if !opened && own == 0 {
			own = -1
		}
		route := mode + " · 本端 " + routeName(own) + "  /  对端 " + routeName(other)
		if route != last {
			emit("route", route)
			last = route
		}
		select {
		case <-ctx.Done():
			return
		case <-d.Wait():
			fail(fmt.Errorf("临时网络接口已关闭，请改用标准模式"))
			return
		case <-l.stop:
			return
		case err := <-done:
			fail(err)
			return
		case <-ticker.C:
		}
	}
}

func (a *endpoint) incomingUDP(ctx context.Context, c net.Conn, m Message) {
	if m.Op == "stream" {
		a.runUDP(ctx, nil, c, m, "host")
		return
	}
	if m.Op == "udp" {
		if !m.Self.High || !m.Self.Fresh || m.Slot == 0 || m.Slot > 63 {
			put(c, Message{Error: "请将主控端更新到新版 ScreenMesh，或改用标准模式"})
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
	}
}
func (a *endpoint) outgoingUDP(ctx context.Context, cmd command) {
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
		emit("error", "对方版本不兼容，请更新两端的 ScreenMesh 或改用标准模式")
		return
	}
	a.runUDP(ctx, t, c, m, "viewer")
}
