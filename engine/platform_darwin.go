package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

const sshPath = "/usr/bin/ssh"

func sshCommand(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, sshPath, args...)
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
func askpass() {
	msg := strings.Join(os.Args[1:], " ")
	script := "on run argv\nset msg to item 1 of argv\nreturn text returned of (display dialog msg with title \"ScreenMesh · SSH 登录\" default answer \"\" with hidden answer buttons {\"取消\",\"登录\"} default button 2 cancel button 1)\nend run"
	if os.Getenv("SSH_ASKPASS_PROMPT") == "confirm" || strings.Contains(msg, "yes/no") {
		script = "on run argv\ndisplay dialog (item 1 of argv) with title \"ScreenMesh · 核对 SSH 主机指纹\" buttons {\"取消\",\"信任并连接\"} default button 1 cancel button 1\nreturn \"yes\"\nend run"
	}
	b, e := exec.Command("/usr/bin/osascript", "-e", script, "--", msg).Output()
	if e != nil {
		os.Exit(1)
	}
	os.Stdout.Write(b)
}
