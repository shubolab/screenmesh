package main

import (
	"log"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
)

// Per-login-session events let a shortcut restore the original WebView and
// keep a second engine from claiming a second device on the relay.
type instanceEvents struct {
	show, quit windows.Handle
	done       chan struct{}
}

func startInstance(name string, background, quit bool) (*instanceEvents, error) {
	exitName := ptr(name + ".Quit")
	if quit {
		handle, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, exitName)
		if err == windows.ERROR_FILE_NOT_FOUND {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		defer windows.CloseHandle(handle)
		return nil, windows.SetEvent(handle)
	}
	show, err := windows.CreateEvent(nil, 0, 0, ptr(name+".Show"))
	if err == windows.ERROR_ALREADY_EXISTS {
		defer windows.CloseHandle(show)
		if background {
			return nil, nil
		}
		return nil, windows.SetEvent(show)
	}
	if err != nil {
		return nil, err
	}
	exit, err := windows.CreateEvent(nil, 0, 0, exitName)
	if err != nil {
		windows.CloseHandle(show)
		if exit != 0 {
			windows.CloseHandle(exit)
		}
		return nil, err
	}
	return &instanceEvents{show: show, quit: exit}, nil
}

func (e *instanceEvents) watch(w webview.WebView, hwnd uintptr) {
	e.done = make(chan struct{})
	go func() {
		defer close(e.done)
		for {
			event, err := windows.WaitForMultipleObjects([]windows.Handle{e.quit, e.show}, false, windows.INFINITE)
			if err != nil {
				return
			}
			if event == windows.WAIT_OBJECT_0 {
				w.Dispatch(w.Terminate)
				return
			}
			w.Dispatch(func() { showMainWindow(hwnd) })
		}
	}()
}

func (e *instanceEvents) close() {
	if e.done != nil {
		windows.SetEvent(e.quit)
		<-e.done
	}
	windows.CloseHandle(e.quit)
	windows.CloseHandle(e.show)
}

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	controls        = windows.NewLazySystemDLL("comctl32.dll")
	setSubclass     = controls.NewProc("SetWindowSubclass")
	defSubclassProc = controls.NewProc("DefSubclassProc")
	notifyIcon      = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	showWindow      = user32.NewProc("ShowWindow")
	foreground      = user32.NewProc("SetForegroundWindow")
)

const (
	trayMessage  = 0x8001 // WM_APP + 1, WM_APP itself is go-webview2's Dispatch
	wmClose      = 0x0010
	wmSysCommand = 0x0112
	scMinimize   = 0xF020
	nimAdd       = 0
	nimModify    = 1
	nimDelete    = 2
)

// NOTIFYICONDATAW. Use the default notification version, so lParam contains
// the mouse message and wParam contains the icon ID.
type notificationIcon struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, stateMask    uint32
	info                [256]uint16
	timeout             uint32
	infoTitle           [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloonIcon         uintptr
}

type systemTray struct {
	app            *app
	view           webview.WebView
	icon           notificationIcon
	taskbarCreated uintptr
	registered     bool
}

func (a *app) installTray(w webview.WebView, background bool) *systemTray {
	t := &systemTray{app: a, view: w}
	t.icon = notificationIcon{size: uint32(unsafe.Sizeof(t.icon)), window: a.window, id: 1,
		flags: 1 | 2 | 4, callback: trayMessage} // NIF_MESSAGE | NIF_ICON | NIF_TIP
	copy(t.icon.tip[:], windows.StringToUTF16("ScreenMesh"))
	// The WebView's class owns the shared icon from the EXE resource.
	t.icon.icon, _, _ = user32.NewProc("GetClassLongPtrW").Call(a.window, ^uintptr(33)) // GCLP_HICONSM = -34
	if t.icon.icon == 0 {
		t.icon.icon, _, _ = user32.NewProc("GetClassLongPtrW").Call(a.window, ^uintptr(13)) // GCLP_HICON = -14
	}
	if t.icon.icon == 0 {
		t.icon.icon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512) // IDI_APPLICATION
	}
	t.taskbarCreated, _, _ = user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(ptr("TaskbarCreated"))))
	if t.icon.icon != 0 && t.taskbarCreated != 0 && setSubclass.Find() == nil && defSubclassProc.Find() == nil {
		if ok, _, err := setSubclass.Call(a.window, windows.NewCallback(t.callback), 1, 0); ok != 0 {
			t.register(background)
			return t
		} else {
			log.Printf("SetWindowSubclass failed: %v", err)
		}
	}
	// Shell unavailable: leave a regular, visible window with a working X.
	log.Printf("Tray unavailable (icon=%t, taskbar message=%t)", t.icon.icon != 0, t.taskbarCreated != 0)
	showWindow.Call(a.window, windows.SW_SHOW)
	return t
}

func (t *systemTray) notify(action uintptr) bool {
	ok, _, _ := notifyIcon.Call(action, uintptr(unsafe.Pointer(&t.icon)))
	return ok != 0
}

func (t *systemTray) remove() {
	if t.registered {
		t.registered = false
		t.notify(nimDelete)
	}
}

func (t *systemTray) register(background bool) {
	// Explorer also broadcasts TaskbarCreated after some display changes.
	// An existing icon can be updated instead of registering it twice.
	ready := t.notify(nimAdd) || t.notify(nimModify)
	if !ready {
		log.Print("Shell_NotifyIconW could not register a tray icon")
	}
	if ready && t.registered {
		return
	}
	t.registered = ready
	hwnd := t.icon.window
	// The shell only notices a change in taskbar eligibility while hidden.
	const exStyle, toolWindow, appWindow = ^uintptr(19), 0x80, 0x40000 // GWL_EXSTYLE = -20
	showWindow.Call(hwnd, windows.SW_HIDE)
	style, _, _ := user32.NewProc("GetWindowLongPtrW").Call(hwnd, exStyle)
	if ready {
		style = style&^appWindow | toolWindow
	} else {
		style = style&^toolWindow | appWindow
	}
	user32.NewProc("SetWindowLongPtrW").Call(hwnd, exStyle, style)
	if !ready || !background {
		showWindow.Call(hwnd, windows.SW_SHOW)
	}
}

func showMainWindow(hwnd uintptr) {
	if minimized, _, _ := user32.NewProc("IsIconic").Call(hwnd); minimized != 0 {
		showWindow.Call(hwnd, windows.SW_RESTORE)
	} else {
		showWindow.Call(hwnd, windows.SW_SHOW)
	}
	foreground.Call(hwnd)
}

func (t *systemTray) callback(hwnd, msg, wp, lp, id, data uintptr) uintptr {
	switch msg {
	case t.taskbarCreated:
		t.register(false)
		return 0
	case wmClose, wmSysCommand:
		if t.registered && (msg == wmClose || wp&0xfff0 == scMinimize) {
			showWindow.Call(hwnd, windows.SW_HIDE)
			return 0
		}
	case trayMessage:
		switch lp {
		case 0x0202: // WM_LBUTTONUP
			showMainWindow(hwnd)
		case 0x0205: // WM_RBUTTONUP
			t.menu()
		}
		return 0
	}
	r, _, _ := defSubclassProc.Call(hwnd, msg, wp, lp)
	return r
}

func (t *systemTray) menu() {
	hwnd := t.icon.window
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		showMainWindow(hwnd)
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	appendItem := user32.NewProc("AppendMenuW")
	appendItem.Call(menu, 0, 1, uintptr(unsafe.Pointer(ptr("显示主窗口"))))
	// Never stall the UI thread while a native file chooser owns app.mu.
	if t.app.mu.TryLock() {
		status := t.app.updateState
		t.app.mu.Unlock()
		if status.State == "available" {
			appendItem.Call(menu, 0, 2, uintptr(unsafe.Pointer(ptr("查看新版本 "+status.Version))))
		}
	}
	appendItem.Call(menu, 0x800, 0, 0) // MF_SEPARATOR
	appendItem.Call(menu, 0, 3, uintptr(unsafe.Pointer(ptr("退出 ScreenMesh"))))
	var p struct{ x, y int32 }
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
	foreground.Call(hwnd)
	cmd, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(p.x), uintptr(p.y), 0, hwnd, 0)
	user32.NewProc("PostMessageW").Call(hwnd, 0, 0, 0)
	switch cmd {
	case 1:
		showMainWindow(hwnd)
	case 2:
		go t.app.command(operation{Op: "openRelease"})
	case 3:
		t.view.Terminate()
	}
}
