package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

//go:embed index.html
var page []byte

//go:embed viewer.bundle.js
var viewer []byte

var version = "dev"

type prefs struct {
	Target      string
	Identity    string
	Allow       bool
	AutoConnect bool
}
type app struct {
	*localUI
	eventFeed
	updateChecker
	mu                        sync.Mutex
	settings                  prefs
	dir, config, machine, rdp string
	identity, activeTarget    string
	window                    uintptr
	process                   *exec.Cmd
	input                     io.WriteCloser
}

func (a *app) save() error {
	b, _ := json.Marshal(a.settings)
	return os.WriteFile(a.config, b, 0600)
}

func (a *app) keyName() string {
	if a.identity == "" {
		return ""
	}
	return filepath.Base(a.identity)
}

func (a *app) subscribe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	flush := w.(http.Flusher)
	a.mu.Lock()
	messages, resumed := a.listen(r.Header.Get("Last-Event-ID"))
	if !resumed {
		a.notify("config", map[string]any{
			"name": a.machine, "chip": "x64", "identity": a.keyName(), "allow": a.settings.Allow,
			"target": a.settings.Target, "activeTarget": a.activeTarget,
			"version": version, "update": a.updateState, "startup": startup(nil), "autoConnect": a.settings.AutoConnect,
			"initial": a.seq == 0, "running": a.process != nil,
		})
		if a.updateState.State == "" {
			a.checkUpdate()
		}
	}
	a.mu.Unlock()
	flush.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case b, ok := <-messages:
			if !ok {
				return
			}
			if _, err := w.Write(b); err != nil {
				return
			}
			flush.Flush()
		}
	}
}
func (a *app) leave() {
	a.clearViewer()
	a.rdp = ""
	if a.input != nil {
		a.input.Close()
	}
	a.process = nil
	a.input = nil
	a.activeTarget = ""
}
func (a *app) command(cmd operation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch cmd.Op {
	case "join":
		if a.process != nil || cmd.Target == "" {
			return
		}
		a.start(cmd.Target, cmd.Automatic && a.settings.AutoConnect)
		return
	case "leave":
		a.leave()
		a.notify("left", true)
		return
	case "pick", "reset":
		if a.process != nil {
			return
		}
		if cmd.Op == "pick" {
			if file := chooseKey(a.window); file != "" {
				a.identity = file
			}
		} else {
			a.identity = ""
		}
		a.notify("identity", a.keyName())
		return
	case "show":
		a.openRDP()
		return
	case "settings":
		openSettings()
		return
	case "checkUpdate":
		a.checkUpdate()
		return
	case "openRelease":
		a.openRelease()
		return
	case "startup":
		a.notify("startup", startup(cmd.Enabled))
		return
	case "startupSettings":
		windows.ShellExecute(0, ptr("open"), ptr("ms-settings:startupapps"), nil, nil, windows.SW_SHOWNORMAL)
		return
	case "autoConnect":
		if cmd.Enabled != nil {
			previous := a.settings.AutoConnect
			a.settings.AutoConnect = *cmd.Enabled && a.settings.Target != ""
			if a.save() != nil {
				a.settings.AutoConnect = previous
				a.notify("error", "无法保存自动连接设置，请检查本地配置文件的权限。")
			}
		}
		a.notify("autoConnect", a.settings.AutoConnect)
		return
	case "allow":
		a.settings.Allow = cmd.Allow
		if a.save() != nil {
			a.notify("error", "无法保存被控设置，本次更改仅在当前运行期间有效。")
		}
	case "stop", "tcp", "rdp", "refresh":
	default:
		return
	}
	if a.input != nil {
		_ = json.NewEncoder(a.input).Encode(cmd)
	}
}
func (a *app) start(address string, automatic bool) {
	allow := "no"
	if a.settings.Allow {
		allow = "yes"
	}
	cmd := exec.Command(filepath.Join(a.dir, "Helpers", "ScreenMeshEngine.exe"), "join", address, a.machine, "x64", allow)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	auto := "0"
	if automatic {
		auto = "1"
	}
	cmd.Env = append(os.Environ(), "SCREENMESH_SSH_IDENTITY="+a.identity, "SCREENMESH_AUTO_CONNECT="+auto)
	input, err := cmd.StdinPipe()
	if err == nil {
		var output io.ReadCloser
		output, err = cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err == nil {
			a.input, a.process = input, cmd
			a.activeTarget = address
			go a.consume(cmd, output, address)
			return
		}
		input.Close()
	}
	a.notify("error", "无法启动网络组件，请重新安装 ScreenMesh。")
	a.notify("left", true)
}
func (a *app) consume(cmd *exec.Cmd, output io.Reader, address string) {
	scan := bufio.NewScanner(output)
	scan.Buffer(make([]byte, 4096), 256*1024)
	failed, saved := false, false
	for scan.Scan() {
		var m struct {
			Event string
			Value any
		}
		if json.Unmarshal(scan.Bytes(), &m) != nil {
			continue
		}
		a.mu.Lock()
		if a.process == cmd {
			value, _ := m.Value.(string)
			switch m.Event {
			case "open":
				url, err := a.newViewer(value)
				if err == nil {
					a.notify("viewer", url)
				} else {
					a.notify("error", err.Error())
				}
			case "openRDP":
				a.rdp = value
				a.notify(m.Event, value)
				a.openRDP()
			default:
				if m.Event == "error" {
					failed = true
				}
				if m.Event == "online" && !saved {
					saved = true
					a.settings.Target = address
					a.settings.Identity = a.identity
					if a.save() != nil {
						a.notify("error", "无法保存此次连接，下次启动可能仍会使用原来的中转机。")
					}
				}
				if m.Event == "ended" || m.Event == "reconnect" {
					a.clearViewer()
					a.rdp = ""
				}
				a.notify(m.Event, m.Value)
			}
		}
		a.mu.Unlock()
	}
	cmd.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.process == cmd {
		a.leave()
		if !failed {
			a.notify("error", "SSH 连接已结束。")
		}
		a.notify("left", true)
	}
}

func (a *app) openRDP() {
	dest, err := netip.ParseAddrPort(a.rdp)
	if err != nil || dest.Port() == 0 || dest.Addr().String() != "127.0.0.2" || dest.String() != a.rdp {
		return
	}
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "mstsc.exe")
	cmd := exec.Command(path, "/v:"+a.rdp, "/prompt")
	if cmd.Start() != nil {
		a.notify("error", "无法启动 mstsc，请确认已安装 Windows 远程桌面连接。")
	} else {
		go cmd.Wait()
	}
}
func ptr(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func openSettings() {
	windows.ShellExecute(0, ptr("open"), ptr("ms-settings:remotedesktop"), nil, nil, windows.SW_SHOWNORMAL)
}
func chooseKey(owner uintptr) string {
	var buf [32768]uint16
	var ofn struct {
		size                           uint32
		owner, instance                uintptr
		filter, custom                 *uint16
		maxCustom, index               uint32
		file                           *uint16
		length                         uint32
		fileTitle                      *uint16
		titleLength                    uint32
		initial, title                 *uint16
		flags                          uint32
		offset, extOffset              uint16
		ext                            *uint16
		data, hook, template, reserved uintptr
		dwReserved, extra              uint32
	}
	ofn.size = uint32(unsafe.Sizeof(ofn))
	ofn.owner = owner
	ofn.file = &buf[0]
	ofn.length = uint32(len(buf))
	home, _ := os.UserHomeDir()
	ofn.initial = ptr(filepath.Join(home, ".ssh"))
	ofn.title = ptr("选择 SSH 私钥")
	ofn.flags = 0x80000 | 0x1000 | 0x800 | 8
	getFile := windows.NewLazySystemDLL("comdlg32.dll").NewProc("GetOpenFileNameW")
	ok, _, _ := getFile.Call(uintptr(unsafe.Pointer(&ofn)))
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func main() {
	runtime.LockOSThread()
	exe, _ := os.Executable()
	mode := ""
	if len(os.Args) == 2 {
		mode = os.Args[1]
	}
	if mode == "--background" {
		// go-webview2 always calls ShowWindow while creating the WebView.
		// STARTUPINFO hides that first show, before we can install the tray.
		cmd := exec.Command(exe, "--tray")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if cmd.Start() == nil {
			cmd.Process.Release()
			return
		}
	}
	background := mode == "--tray" || mode == "--background"
	instance, err := startInstance(`Local\ScreenMesh`, background, mode == "--quit")
	if err != nil {
		windows.MessageBox(0, ptr("无法与 ScreenMesh 进程通信。"), ptr("ScreenMesh"), windows.MB_ICONERROR)
		return
	}
	if instance == nil {
		return
	}
	defer instance.close()
	local := filepath.Join(os.Getenv("LOCALAPPDATA"), "ScreenMesh")
	os.MkdirAll(local, 0700)
	a := &app{dir: filepath.Dir(exe), config: filepath.Join(local, "settings.json")}
	a.machine, _ = os.Hostname()
	data, _ := os.ReadFile(a.config)
	if json.Unmarshal(data, &a.settings) != nil {
		a.settings = prefs{}
	}
	a.identity = a.settings.Identity
	fail := func(msg string) { windows.MessageBox(0, ptr(msg), ptr("ScreenMesh"), windows.MB_ICONERROR) }
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		fail("请安装 Microsoft Edge WebView2 Runtime 后重试。")
		return
	}
	w := webview.NewWithOptions(webview.WebViewOptions{AutoFocus: true, DataPath: filepath.Join(local, "WebView2"),
		WindowOptions: webview.WindowOptions{Title: "ScreenMesh", Width: 940, Height: 730, Center: true, IconId: 1}})
	if w == nil {
		fail("无法打开 WebView2 窗口。")
		return
	}
	defer w.Destroy()
	w.SetSize(660, 620, webview.HintMin)
	a.window = uintptr(w.Window())
	tray := a.installTray(w, background)
	defer tray.remove()
	// WebView2 shows a window and pumps messages during initialization.
	// Expose the UI listener only once the window's close handler is installed.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		fail("无法启动本地界面。")
		return
	}
	a.localUI = &localUI{host: ln.Addr().String(), root: "/" + nonce() + "/", commands: a.command, events: a.subscribe,
		html: bytes.Replace(page, []byte("<!--VIEWER-->"), []byte(`<script type="module" src="viewer.js"></script>`), 1), viewer: viewer}
	instance.watch(w, a.window)
	server := &http.Server{Handler: a.localUI, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(ln)
	w.Navigate("http://" + a.host + a.root)
	w.Run()
	server.Close()
	a.mu.Lock()
	a.stopUpdates()
	a.leave()
	a.mu.Unlock()
}
