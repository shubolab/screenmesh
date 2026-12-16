package main

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/tun"

	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The privileged process configures one fixed point-to-point link and hands
// the file descriptor to the ordinary user. It never reads pairing material.
func privileged(role, path string) error {
	if os.Geteuid() != 0 {
		return errors.New("需要管理员授权")
	}
	os.Unsetenv("WG_TUN_NAME_FILE")
	d, e := tun.CreateTUN("utun", mtu)
	if e != nil {
		return e
	}
	defer d.Close()
	name, e := d.Name()
	if e != nil {
		return e
	}
	local, peer := ips(role)
	if msg, e := exec.Command("/sbin/ifconfig", name, "inet", local, peer, "netmask", "255.255.255.255", "up").CombinedOutput(); e != nil {
		return fmt.Errorf("ifconfig: %v %s", e, msg)
	}
	rt, e := exec.Command("/sbin/route", "-n", "get", peer).Output()
	if e != nil || !strings.Contains(string(rt), "interface: "+name+"\n") {
		if msg, e := exec.Command("/sbin/route", "-n", "add", "-host", peer, "-interface", name).CombinedOutput(); e != nil {
			return fmt.Errorf("route: %v %s", e, msg)
		}
	}
	c, e := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		return e
	}
	defer c.Close()
	_, _, e = c.WriteMsgUnix([]byte("T"), unix.UnixRights(int(d.File().Fd())), nil)
	return e
}
func requestInterface(ctx context.Context, role string) (tun.Device, error) {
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
	script := "on run argv\n do shell script (quoted form of item 1 of argv) & \" setup \" & (quoted form of item 2 of argv) & \" \" & (quoted form of item 3 of argv) with administrator privileges\nend run"
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, exe, role, path)
	if msg, e := cmd.CombinedOutput(); e != nil {
		return nil, fmt.Errorf("创建临时网络接口失败 %s", msg)
	}
	l.SetDeadline(time.Now().Add(time.Second * 4))
	c, e := l.AcceptUnix()
	if e != nil {
		return nil, e
	}
	defer c.Close()
	buf := make([]byte, unix.CmsgSpace(4))
	_, n, _, _, e := c.ReadMsgUnix(make([]byte, 1), buf)
	if e != nil {
		return nil, e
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
	unix.SetNonblock(fds[0], true)
	f := os.NewFile(uintptr(fds[0]), "utun")
	return tun.CreateTUNFromFile(f, 0)
}
