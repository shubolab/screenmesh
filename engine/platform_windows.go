package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var sshPath = filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh.exe")

func sshCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, sshPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func checkSharing() bool {
	// A random process listening on 3389 must not turn a disabled desktop on.
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Terminal Server`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	denied, _, err := key.GetIntegerValue("fDenyTSConnections")
	if err != nil || denied != 0 {
		return false
	}
	c, err := net.DialTimeout("tcp4", "127.0.0.1:3389", time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func wide(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

// Called only by OpenSSH as an askpass subprocess. Credentials go back via
// its private stdout pipe. Never pass the prompt through a shell.
func askpass() {
	msg := strings.Join(os.Args[1:], " ")
	if os.Getenv("SSH_ASKPASS_PROMPT") == "confirm" || strings.Contains(msg, "yes/no") {
		id, _ := windows.MessageBox(0, wide(msg), wide("ScreenMesh · 核对 SSH 主机指纹"), windows.MB_YESNO|windows.MB_ICONWARNING|windows.MB_DEFBUTTON2)
		if id != 6 /* IDYES */ {
			os.Exit(1)
		}
		fmt.Println("yes")
		return
	}
	var ui struct {
		Size             uint32
		Window           windows.Handle
		Message, Caption *uint16
		Banner           windows.Handle
	}
	ui.Size = uint32(unsafe.Sizeof(ui))
	ui.Message = wide(msg)
	ui.Caption = wide("ScreenMesh · SSH 登录")
	var user [514]uint16
	copy(user[:], []uint16{'S', 'S', 'H'})
	var password [256]uint16
	const noPersist, alwaysShow, generic, keepUsername = 0x2, 0x80, 0x40000, 0x100000
	prompt := windows.NewLazySystemDLL("credui.dll").NewProc("CredUIPromptForCredentialsW")
	result, _, _ := prompt.Call(uintptr(unsafe.Pointer(&ui)), uintptr(unsafe.Pointer(wide("ScreenMesh SSH"))), 0, 0,
		uintptr(unsafe.Pointer(&user[0])), uintptr(len(user)), uintptr(unsafe.Pointer(&password[0])), uintptr(len(password)), 0,
		noPersist|alwaysShow|generic|keepUsername)
	if result != 0 {
		os.Exit(1)
	}
	fmt.Println(windows.UTF16ToString(password[:]))
	clear(password[:])
}

// The Apple virtual interface is never available on Windows.
type interfacePool struct{}

func (*interfacePool) releaseIdle() {}
func (*interfacePool) close()       {}
func supportsHigh() bool            { return false }
func managedDesktop() bool          { return false }
func privileged(_, _ string) error  { return errors.New("Windows 不支持苹果虚拟网卡") }
func (*endpoint) incomingUDP(_ context.Context, c net.Conn, _ Message) {
	_ = put(c, Message{Error: "Windows 仅提供 RDP"})
}
func (*endpoint) outgoingUDP(context.Context, command) {
	emit("error", "Windows 不支持苹果 UDP 模式")
}
