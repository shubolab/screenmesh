package main

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"

	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The privileged child is local to one app connection and one role.
// Only accept a slot number, never commands, paths or network addresses.
// The child has no login item, daemon or password storage.
const idleLease = 10 * time.Minute

func privileged(role, path string) error {
	if os.Geteuid() != 0 || (role != "host" && role != "viewer") {
		return errors.New("临时网络接口授权无效")
	}
	os.Unsetenv("WG_TUN_NAME_FILE")
	c, e := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return e
	}
	defer c.Close()
	for {
		c.SetReadDeadline(time.Now().Add(idleLease + 3*time.Second))
		var b [1]byte
		if _, e := io.ReadFull(c, b[:]); e != nil {
			return nil
		}
		if b[0] < 1 || b[0] > 63 {
			return errors.New("invalid slot")
		}
		c.SetReadDeadline(time.Time{})
		if err := provideInterface(c, role, b[0]); err != nil {
			return err
		}
		if _, e := c.Write([]byte{'R'}); e != nil {
			return nil
		}
	}
}

func provideInterface(c *net.UnixConn, role string, slot byte) error {
	d, e := tun.CreateTUN("utun", mtu)
	if e != nil {
		return e
	}
	defer d.Close()
	name, e := d.Name()
	if e != nil {
		return e
	}
	local, peer := slotIPs(role, slot)
	if msg, e := exec.Command("/sbin/ifconfig", name, "inet", local, peer, "netmask", "255.255.255.255", "up").CombinedOutput(); e != nil {
		return fmt.Errorf("ifconfig: %v %s", e, msg)
	}
	rt, e := exec.Command("/sbin/route", "-n", "get", peer).Output()
	if e != nil || !strings.Contains(string(rt), "interface: "+name+"\n") {
		if msg, e := exec.Command("/sbin/route", "-n", "add", "-host", peer, "-interface", name).CombinedOutput(); e != nil {
			return fmt.Errorf("route: %v %s", e, msg)
		}
	}
	if _, _, e = c.WriteMsgUnix([]byte{'T'}, unix.UnixRights(int(d.File().Fd())), nil); e != nil {
		return e
	}
	// Keep the creator and its descriptor alive until this call ends.
	var release [1]byte
	if _, e = io.ReadFull(c, release[:]); e != nil {
		return e
	}
	if release[0] != 0 {
		return errors.New("expected release")
	}
	return nil
}

type interfacePool struct {
	mu     sync.Mutex
	c      *net.UnixConn
	role   string
	idle   *time.Timer
	busy   bool
	closed bool
}

func (p *interfacePool) clear() {
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	if p.c != nil {
		emit("lease", false)
		p.c.Close()
		p.c = nil
	}
	p.busy = false
}
func (p *interfacePool) releaseIdle() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.busy {
		p.clear()
	}
}
func (p *interfacePool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.clear()
}

type leasedInterface struct {
	tun.Device
	pool    *interfacePool
	control *net.UnixConn
	once    sync.Once
	err     error
}

func (l *leasedInterface) Close() error {
	l.once.Do(func() {
		l.err = l.Device.Close()
		p := l.pool
		p.mu.Lock()
		defer p.mu.Unlock()
		c := l.control
		if p.c != c {
			return
		}
		c.SetDeadline(time.Now().Add(2 * time.Second))
		var ack [1]byte
		if _, e := c.Write([]byte{0}); e != nil {
			p.clear()
			return
		}
		if _, e := io.ReadFull(c, ack[:]); e != nil || ack[0] != 'R' {
			p.clear()
			return
		}
		c.SetDeadline(time.Time{})
		p.busy = false
		var timer *time.Timer
		timer = time.AfterFunc(idleLease, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.idle == timer && !p.busy {
				p.clear()
			}
		})
		p.idle = timer
		emit("lease", true)
	})
	return l.err
}
func checkRoute(name, role string, slot byte) error {
	local, peer := slotIPs(role, slot)
	iface, e := net.InterfaceByName(name)
	if e != nil || iface.Flags&net.FlagUp == 0 {
		return errors.New("临时网卡已失效，请改用兼容转发")
	}
	addrs, e := iface.Addrs()
	if e != nil {
		return e
	}
	found := false
	for _, a := range addrs {
		if ip, _, e := net.ParseCIDR(a.String()); e == nil && ip.String() == local {
			found = true
			break
		}
	}
	if !found {
		return errors.New("临时网卡未获得本机地址")
	}
	rt, e := exec.Command("/sbin/route", "-n", "get", peer).Output()
	if e != nil || !strings.Contains(string(rt), "interface: "+name+"\n") {
		return errors.New("虚拟地址被其他网络占用，请改用兼容转发")
	}
	return nil
}

func launchInterface(ctx context.Context, role string) (*net.UnixConn, error) {
	prompt, cancel := context.WithCancel(context.Background())
	accepted := false
	defer func() {
		if !accepted {
			cancel()
		}
	}()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	dir, e := os.MkdirTemp("/tmp", "screenmesh-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "fd")
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return nil, e
	}
	defer l.Close()
	exe, e := os.Executable()
	if e != nil {
		return nil, e
	}
	script := "on run argv\n with timeout of 86400 seconds\n do shell script (quoted form of item 1 of argv) & \" setup \" & (quoted form of item 2 of argv) & \" \" & (quoted form of item 3 of argv) with administrator privileges\n end timeout\nend run"
	cmd := exec.CommandContext(prompt, "/usr/bin/osascript", "-e", script, exe, role, path)
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	exited := make(chan error, 1)
	go func() { defer cancel(); exited <- cmd.Wait(); l.Close() }()
	l.SetDeadline(time.Now().Add(120 * time.Second))
	c, e := l.AcceptUnix()
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(e, os.ErrDeadlineExceeded) {
			return nil, errors.New("等待系统授权超时。请在本机确认弹窗，或取消勾选高性能后使用标准 UDP 转发")
		}
		select {
		case <-exited:
			return nil, errors.New("未完成授权或临时网卡创建失败，可使用标准 UDP 转发")
		default:
			return nil, e
		}
	}

	if ctx.Err() != nil {
		c.Close()
		return nil, ctx.Err()
	}
	socket, err := c.SyscallConn()
	trusted := false
	if err == nil {
		err = socket.Control(func(fd uintptr) {
			peer, e := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
			trusted = e == nil && peer.Uid == 0
		})
	}
	if err != nil || !trusted {
		c.Close()
		return nil, errors.New("临时网卡助手身份验证失败")
	}
	accepted = true
	return c, nil
}
func (p *interfacePool) acquire(ctx context.Context, role string, slot byte) (tun.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || ctx.Err() != nil {
		return nil, context.Canceled
	}
	if slot == 0 || slot > 63 {
		return nil, errors.New("请更新两端的 ScreenMesh 后重试")
	}
	if p.busy {
		return nil, errors.New("上一次转发正在结束，请稍后重试")
	}
	if p.idle != nil {
		p.idle.Stop()
		p.idle = nil
	}
	if p.role != role {
		p.clear()
	}
	if p.c == nil {
		emit("route", "正在申请临时网卡授权")
		c, e := launchInterface(ctx, role)
		if e != nil {
			return nil, e
		}
		p.c = c
		p.role = role
	} else {
		emit("route", "正在复用临时网卡授权")
	}
	c := p.c
	ok := false
	defer func() {
		if !ok {
			p.clear()
		}
	}()
	c.SetDeadline(time.Now().Add(6 * time.Second))
	if _, e := c.Write([]byte{slot}); e != nil {
		return nil, errors.New("授权已结束，请重试")
	}
	buf := make([]byte, unix.CmsgSpace(4))
	marker := make([]byte, 1)
	length, n, flags, _, e := c.ReadMsgUnix(marker, buf)
	if e != nil {
		return nil, e
	}
	if length != 1 || marker[0] != 'T' || flags&unix.MSG_CTRUNC != 0 {
		return nil, errors.New("未收到临时网卡")
	}
	msgs, e := unix.ParseSocketControlMessage(buf[:n])
	if e != nil || len(msgs) != 1 {
		return nil, errors.New("接口传递失败")
	}
	fds, e := unix.ParseUnixRights(&msgs[0])
	if e != nil || len(fds) != 1 {
		return nil, errors.New("接口无效")
	}
	unix.CloseOnExec(fds[0])
	if e = unix.SetNonblock(fds[0], true); e != nil {
		unix.Close(fds[0])
		return nil, e
	}
	f := os.NewFile(uintptr(fds[0]), "utun")
	dev, e := tun.CreateTUNFromFile(f, 0)
	if e != nil {
		return nil, e
	}
	name, e := dev.Name()
	if e == nil {
		e = checkRoute(name, role, slot)
	}
	if e != nil {
		dev.Close()
		return nil, e
	}

	ok = true
	c.SetDeadline(time.Time{})
	p.busy = true
	return &leasedInterface{Device: dev, pool: p, control: c}, nil
}
func supportsHigh() bool {
	if runtime.GOARCH != "arm64" {
		return false
	}
	var sys unix.Utsname
	if unix.Uname(&sys) != nil {
		return false
	}
	major, _, _ := strings.Cut(unix.ByteSliceToString(sys.Release[:]), ".")
	n, e := strconv.Atoi(major)
	return e == nil && n >= 23
}

// Verify the RFB greeting over the actual path before launching the native
// viewer. Bind to this interface so another tunnel cannot answer the probe.
func probeDesktop(parent context.Context, name string, slot byte) error {
	if e := checkRoute(name, "viewer", slot); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(parent, 7*time.Second)
	defer cancel()
	virtualViewer, virtualHost := slotIPs("viewer", slot)
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(virtualViewer)}}
	conn, e := d.DialContext(ctx, "tcp4", virtualHost+":5900")
	if e != nil {
		return fmt.Errorf("无法通过临时网卡访问对方的屏幕共享，请改用标准模式")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var header [12]byte
	if _, e = io.ReadFull(conn, header[:]); e != nil || !strings.HasPrefix(string(header[:]), "RFB ") {
		return errors.New("对方屏幕共享握手未通过，请检查共享设置或使用标准模式")
	}
	return nil
}
