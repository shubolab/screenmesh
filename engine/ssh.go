//go:build darwin || windows

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/yamux"
)

var hostRE = regexp.MustCompile("^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?([a-zA-Z0-9_][a-zA-Z0-9_.-]*)(:([0-9]{1,5}))?$")

func sshArgs(address string) ([]string, error) {
	address = strings.TrimPrefix(strings.TrimSpace(address), "ssh://")
	m := hostRE.FindStringSubmatch(address)
	if m == nil {
		return nil, errors.New("请填写 SSH 别名或地址，例如 home 或 user@host:2222，无需输入 ssh")
	}
	a := []string{"-T", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=12", "-o", "ServerAliveCountMax=3", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "PermitLocalCommand=no", "-o", "NumberOfPasswordPrompts=2", "-o", "Compression=no"}
	if m[4] != "" {
		port, _ := strconv.Atoi(m[4])
		if port < 1 || port > 65535 {
			return nil, errors.New("SSH 端口应为 1 到 65535 之间的数字")
		}
		a = append(a, "-p", m[4])
	}
	return append(a, "--", m[1]+m[2]), nil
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
	info, _ := sshCommand(ctx, append([]string{"-G"}, args...)...).Output()
	fields := map[string]string{}
	for _, line := range strings.Split(string(info), "\n") {
		k, v, ok := strings.Cut(line, " ")
		if ok {
			fields[k] = strings.TrimSpace(v)
		}
	}
	return fields["hostname"], fields["user"], fields["port"]
}
func openSSH(ctx context.Context, address, dir string) (*yamux.Session, string, error) {
	return dialSSH(ctx, address, dir, false)
}

var errSSHUnavailable = errors.New("SSH 连接失败，请检查网络、地址和中转机")

// Inspect only a bounded tail, after Wait has drained stderr. Never forward
// arbitrary SSH or remote shell output to the UI.
type sshLog []byte

func (l *sshLog) Write(p []byte) (int, error) {
	*l = append(*l, p...)
	if len(*l) > 4096 {
		*l = (*l)[len(*l)-4096:]
	}
	return len(p), nil
}

func (l sshLog) failure(exitCode int) error {
	msg := string(l)
	switch {
	case strings.Contains(msg, "Host key verification failed"), strings.Contains(msg, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return errors.New("SSH 主机指纹未通过校验，请核对服务器身份后手动连接")
	case strings.Contains(msg, "Permission denied"), strings.Contains(msg, "Authentication failed"), strings.Contains(msg, "Too many authentication failures"):
		return errors.New("SSH 认证失败，请检查账户或私钥后手动连接")
	case exitCode == 31 || exitCode == 32:
		return errors.New("中转机需使用 x86_64 或 ARM64 的 Linux 系统")
	case exitCode >= 0 && exitCode < 255:
		return errors.New("中转程序初始化失败，请检查中转机的运行环境和账户权限")
	}
	return errSSHUnavailable
}

// yamux.Close waits for both its reader and writer. Closing stdin alone can
// leave the reader waiting for a dead network or an unresponsive SSH server.
type sshProcess struct {
	io.Reader
	io.Writer
	stdin, stdout io.Closer
	cmd           *exec.Cmd
}

func (p *sshProcess) Close() error {
	p.cmd.Process.Kill()
	return p.wait()
}

func (p *sshProcess) wait() error {
	p.stdin.Close()
	p.stdout.Close()
	return p.cmd.Wait()
}

func dialSSH(ctx context.Context, address, dir string, retry bool) (session *yamux.Session, host string, err error) {
	a, e := sshArgs(address)
	if e != nil {
		return nil, "", e
	}
	script, bins, e := bootstrap(dir)
	if e != nil {
		return nil, "", e
	}
	if _, err := os.Stat(sshPath); err != nil {
		return nil, "", errors.New("请在系统的可选功能中安装 OpenSSH 客户端")
	}
	host, _, _ = resolveSSH(ctx, a)
	if file := os.Getenv("SCREENMESH_SSH_IDENTITY"); file != "" {
		a = append([]string{"-i", file, "-o", "IdentitiesOnly=yes"}, a...)
	}
	if host == "" {
		return nil, "", errors.New("无法解析 SSH 地址")
	}
	askpass := "force"
	timeout := 160 * time.Second
	if retry {
		// A background retry must never start a series of password dialogs.
		a = append([]string{"-o", "BatchMode=yes"}, a...)
		askpass = "never"
		timeout = 30 * time.Second
	}
	cmd := sshCommand(ctx, append(a, script)...)
	exe, _ := os.Executable()
	cmd.Env = append(os.Environ(), "SSH_ASKPASS="+exe, "SSH_ASKPASS_REQUIRE="+askpass, "SCREENMESH_ASKPASS=1")
	var log sshLog
	cmd.Stderr = io.MultiWriter(os.Stderr, &log)
	cmd.WaitDelay = time.Second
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
	reader := bufio.NewReader(out)
	process := &sshProcess{reader, in, in, out, cmd}
	timer := time.AfterFunc(timeout, func() { cmd.Process.Kill(); out.Close() })
	stop := context.AfterFunc(ctx, func() { out.Close(); in.Close() })
	defer func() {
		stop()
		timedOut := !timer.Stop()
		if session == nil {
			// Let ssh report its actual exit status (including bootstrap
			// failures), but bound the wait if it closed stdout and hung.
			kill := time.AfterFunc(time.Second, func() { cmd.Process.Kill() })
			process.wait()
			if kill.Stop() && !timedOut && err == errSSHUnavailable {
				err = log.failure(cmd.ProcessState.ExitCode())
			}
		}
	}()
	for n := 0; n < 40; n++ {
		line, e := reader.ReadString('\n')
		if e != nil {
			return nil, "", errSSHUnavailable
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "SM3:SEND:") {
			data, ok := bins[strings.TrimPrefix(line, "SM3:SEND:")]
			if !ok {
				return nil, "", errors.New("中转机架构不支持")
			}
			if _, e = in.Write(data); e != nil {
				return nil, "", errSSHUnavailable
			}
		}
		if line == "SM3:READY" {
			session, e = yamux.Client(process, muxConfig())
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
