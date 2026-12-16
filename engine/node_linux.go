package main

import (
	"fmt"
	"github.com/hashicorp/yamux"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

type node struct {
	session *yamux.Session
	self    atomic.Pointer[DeviceInfo]
	dir     string
	busy    atomic.Bool
	bind    string
}

var validID = regexp.MustCompile("^[a-f0-9]{20}$")

func (n *node) path(id string) string { return filepath.Join(n.dir, id+".sock") }
func (n *node) list() []DeviceInfo {
	result := []DeviceInfo{}
	files, _ := os.ReadDir(n.dir)
	for _, f := range files {
		id := strings.TrimSuffix(f.Name(), ".sock")
		if !validID.MatchString(id) || id == n.self.Load().ID || len(result) >= 64 {
			continue
		}
		c, e := net.DialTimeout("unix", n.path(id), 150*time.Millisecond)
		if e != nil {
			continue
		}
		c.SetDeadline(time.Now().Add(350 * time.Millisecond))
		put(c, Message{Op: "info", Self: DeviceInfo{Platform: n.self.Load().Platform}})
		m, e := get(c)
		c.Close()
		if e == nil && m.Self.ID == id {
			result = append(result, m.Self)
		}
	}
	return result
}
func reject(c net.Conn, msg string) { put(c, Message{Error: msg}) }
func (n *node) fromClient(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	m, e := get(c)
	if e != nil {
		return
	}
	switch m.Op {
	case "list":
		s := *n.self.Load()
		s.Sharing = m.Self.Sharing
		s.Managed = m.Self.Managed
		n.self.Store(&s)
		put(c, Message{Devices: n.list()})
	case "tcp", "rdp", "udp", "stream":
		if !validID.MatchString(m.Dest) || m.Dest == n.self.Load().ID {
			reject(c, "无效设备")
			return
		}
		other, e := net.DialTimeout("unix", n.path(m.Dest), 2*time.Second)
		if e != nil {
			reject(c, "设备已离线")
			return
		}
		defer other.Close()
		m.Self = *n.self.Load()
		if put(other, m) != nil {
			return
		}
		c.SetDeadline(time.Time{})
		copyBoth(c, other)
	}
}
func (n *node) fromPeer(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	m, e := get(c)
	if e != nil {
		return
	}
	host := *n.self.Load()
	if m.Op == "info" {
		// Old clients render every reachable computer as an Apple desktop.
		if m.Self.Platform == "" && !host.mac() {
			host.Sharing = false
		}
		put(c, Message{Self: host})
		return
	}
	if !host.accepts(m.Self, m.Op) {
		reject(c, "连接协议与设备系统不匹配")
		return
	}
	if !host.Sharing {
		reject(c, "对方未开启被控或远程桌面服务")
		return
	}
	r := router{realtime: m.Op == "udp" && m.Slot > 0 && m.Self.Fresh && n.self.Load().Fresh}
	if m.Op == "udp" || m.Op == "stream" {
		if !n.busy.CompareAndSwap(false, true) {
			reject(c, "已有 UDP 会话")
			return
		}
		defer n.busy.Store(false)
		if r.start(n.bind+":65526") != nil && r.start(n.bind+":0") != nil {
			reject(c, "无法绑定 UDP 端口")
			return
		}
		m.IPv6 = r.listen6(n.bind)
		defer r.close()
		m.Port = r.udp.LocalAddr().(*net.UDPAddr).Port
	}
	app, e := n.session.Open()
	if e != nil {
		return
	}
	defer app.Close()
	c.SetDeadline(time.Time{})
	app.SetDeadline(time.Now().Add(145 * time.Second))
	if put(app, m) != nil {
		return
	}
	response, e := get(app)
	if e != nil {
		reject(c, "对方没有响应")
		return
	}
	response.Self = *n.self.Load()
	response.Slot = m.Slot
	response.Port = m.Port
	response.IPv6 = m.IPv6
	if put(c, response) != nil || response.Error != "" {
		return
	}
	app.SetDeadline(time.Time{})
	if m.Op == "tcp" || m.Op == "rdp" {
		copyBoth(app, c)
		return
	}
	done := make(chan struct{}, 2)
	go func() { r.attach(0, app); done <- struct{}{} }()
	go func() { r.attach(1, c); done <- struct{}{} }()
	<-done
	app.SetDeadline(time.Now())
	c.SetDeadline(time.Now())
}
func main() {
	dir := ".sessions-v3"
	if e := os.MkdirAll(dir, 0700); e != nil {
		panic(e)
	}
	fmt.Println("SM3:READY")
	session, e := yamux.Server(pipes{os.Stdin, os.Stdout, os.Stdin}, muxConfig())
	if e != nil {
		return
	}
	defer session.Close()
	intro, e := session.Accept()
	if e != nil {
		return
	}
	m, e := get(intro)
	if e != nil || m.Op != "join" || !validID.MatchString(m.Self.ID) || (!m.Self.mac() && m.Self.Platform != "windows") {
		return
	}
	bind := "0.0.0.0"
	if fields := strings.Fields(os.Getenv("SSH_CONNECTION")); len(fields) == 4 && net.ParseIP(fields[2]).To4() != nil {
		bind = fields[2]
	}
	n := &node{session: session, dir: dir, bind: bind}
	n.self.Store(&m.Self)
	path := n.path(m.Self.ID)
	if _, e := os.Lstat(path); e == nil {
		if old, err := net.DialTimeout("unix", path, time.Second); err == nil {
			old.Close()
			reject(intro, "该设备已在线")
			return
		}
		os.Remove(path)
	}
	ln, e := net.Listen("unix", path)
	if e != nil {
		reject(intro, e.Error())
		return
	}
	defer ln.Close()
	if put(intro, Message{Op: "ok"}) != nil {
		return
	}
	intro.Close()
	go func() {
		for {
			c, e := ln.Accept()
			if e != nil {
				return
			}
			go n.fromPeer(c)
		}
	}()
	for {
		c, e := session.Accept()
		if e != nil {
			return
		}
		go n.fromClient(c)
	}
}
