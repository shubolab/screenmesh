package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/hashicorp/yamux"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var hostRE = regexp.MustCompile("^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?([a-zA-Z0-9_][a-zA-Z0-9_.-]*)(:([0-9]{1,5}))?$")

func sshArgs(address string) ([]string, error) {
	address = strings.TrimPrefix(strings.TrimSpace(address), "ssh://")
	m := hostRE.FindStringSubmatch(address)
	if m == nil {
		return nil, errors.New("请输入 SSH 别名或 user@host:端口")
	}
	a := []string{"-T", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=12", "-o", "ServerAliveCountMax=3", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "PermitLocalCommand=no", "-o", "NumberOfPasswordPrompts=2", "-o", "Compression=no"}
	if m[4] != "" {
		port, _ := strconv.Atoi(m[4])
		if port < 1 || port > 65535 {
			return nil, errors.New("SSH 端口无效")
		}
		a = append(a, "-p", m[4])
	}
	return append(a, "--", m[1]+m[2]), nil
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
func bootstrap(dir string) (string, map[string][]byte, error) {
	payload := map[string][]byte{}
	cases := ""
	for _, arch := range []string{"amd64", "arm64"} {
		b, e := os.ReadFile(filepath.Join(dir, "node-"+arch+".gz"))
		if e != nil {
			return "", nil, e
		}
		payload[arch] = b
		digest := sha256.Sum256(b)
		sha := hex.EncodeToString(digest[:])
		pat := "x86_64|amd64"
		if arch == "arm64" {
			pat = "aarch64|arm64"
		}
		cases += fmt.Sprintf("%s) arch=%s; bytes=%d; digest=%s;;\n", pat, arch, len(b), sha)
	}
	script := `set -eu
umask 077
[ "$(uname -s)" = Linux ] || exit 31
case "$(uname -m)" in
` + cases + `*) exit 32;; esac
mkdir -p "$HOME/.cache/screenmesh-v3"
cd "$HOME/.cache/screenmesh-v3"
chmod 700 .
bin="./node-$digest"
if [ ! -x "$bin" ]; then
    tmp=$(mktemp ./install.XXXXXXXX)
    trap 'rm -f "$tmp" "$tmp.gz"' EXIT
    echo "SM3:SEND:$arch"
    head -c "$bytes" > "$tmp.gz"
    printf "%s  %s\n" "$digest" "$tmp.gz" | sha256sum -c - >/dev/null
    gzip -dc "$tmp.gz" > "$tmp"
    chmod 700 "$tmp"
    mv -f "$tmp" "$bin"
    rm -f "$tmp.gz"
fi
exec "$bin"`
	return "sh -c '" + strings.ReplaceAll(script, "'", "'\\''") + "'", payload, nil
}
func resolveSSH(ctx context.Context, args []string) (string, string, string) {
	info, _ := exec.CommandContext(ctx, "/usr/bin/ssh", append([]string{"-G"}, args...)...).Output()
	fields := map[string]string{}
	for _, line := range strings.Split(string(info), "\n") {
		k, v, ok := strings.Cut(line, " ")
		if ok {
			fields[k] = v
		}
	}
	return fields["hostname"], fields["user"], fields["port"]
}
func openSSH(ctx context.Context, address, dir string) (*yamux.Session, string, error) {
	a, e := sshArgs(address)
	if e != nil {
		return nil, "", e
	}
	script, bins, e := bootstrap(dir)
	if e != nil {
		return nil, "", e
	}
	host, _, _ := resolveSSH(ctx, a)
	if file := os.Getenv("SCREENMESH_SSH_IDENTITY"); file != "" {
		a = append([]string{"-i", file, "-o", "IdentitiesOnly=yes"}, a...)
	}
	if host == "" {
		return nil, "", errors.New("无法解析 SSH 地址")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh", append(a, script)...)
	exe, _ := os.Executable()
	cmd.Env = append(os.Environ(), "SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE=force", "SCREENMESH_ASKPASS=1")
	cmd.Stderr = os.Stderr
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, "", e
	}
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, "", e
	}
	if e = cmd.Start(); e != nil {
		return nil, "", e
	}
	good := false
	defer func() {
		if !good {
			in.Close()
			cmd.Process.Kill()
		}
	}()
	go cmd.Wait()
	timer := time.AfterFunc(160*time.Second, func() { cmd.Process.Kill() })
	defer timer.Stop()
	reader := bufio.NewReader(out)
	for n := 0; n < 40; n++ {
		line, e := reader.ReadString('\n')
		if e != nil {
			return nil, "", errors.New("SSH 登录或初始化失败，请检查地址、账户和登录权限")
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "SM3:SEND:") {
			data, ok := bins[strings.TrimPrefix(line, "SM3:SEND:")]
			if !ok {
				return nil, "", errors.New("中转机架构不支持")
			}
			if _, e = in.Write(data); e != nil {
				return nil, "", e
			}
		}
		if line == "SM3:READY" {
			session, e := yamux.Client(pipes{reader, in, in}, muxConfig())
			good = e == nil
			return session, host, e
		}
	}
	return nil, "", errors.New("中转机初始化异常")
}
func query(s *yamux.Session, q Message, limit time.Duration) (net.Conn, Message, error) {
	return queryContext(context.Background(), s, q, limit)
}
func queryContext(ctx context.Context, s *yamux.Session, q Message, limit time.Duration) (net.Conn, Message, error) {
	c, e := s.Open()
	if e != nil {
		return nil, Message{}, e
	}
	c.SetDeadline(time.Now().Add(limit))
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()); c.Close() })
	defer stop()
	if e := put(c, q); e != nil {
		c.Close()
		return nil, Message{}, e
	}
	result, e := get(c)
	if result.Error != "" {
		e = errors.New(result.Error)
	}
	if e != nil {
		c.Close()
		return nil, result, e
	}
	c.SetDeadline(time.Time{})
	return c, result, nil
}
