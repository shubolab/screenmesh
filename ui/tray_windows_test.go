package main

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestResidentInstance(t *testing.T) {
	name := `Local\ScreenMesh-Test-` + nonce()
	primary, err := startInstance(name, false, false)
	if err != nil || primary == nil {
		t.Fatal("first launch", err)
	}
	defer primary.close()
	launch := func(background, quit bool) {
		t.Helper()
		if duplicate, err := startInstance(name, background, quit); err != nil || duplicate != nil {
			t.Fatal("unexpected second instance", err)
		}
	}
	check := func(handle windows.Handle, want uint32) {
		t.Helper()
		if got, err := windows.WaitForSingleObject(handle, 0); err != nil || got != want {
			t.Fatalf("event = %d, want %d: %v", got, want, err)
		}
	}
	launch(true, false)
	check(primary.show, uint32(windows.WAIT_TIMEOUT))
	launch(false, false)
	check(primary.show, windows.WAIT_OBJECT_0)
	check(primary.quit, uint32(windows.WAIT_TIMEOUT))
	launch(false, true)
	check(primary.quit, windows.WAIT_OBJECT_0)
}

// Exercise the real subclass on a private, offscreen window. No shell icon,
// SSH connection, WebView, or persistent login entry is created by the test.
func TestTrayCloseAndFallback(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd, _, err := user32.NewProc("CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(ptr("STATIC"))), 0,
		0x80000000, ^uintptr(32000), ^uintptr(32000), 1, 1, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal("CreateWindowExW", err)
	}
	defer user32.NewProc("DestroyWindow").Call(hwnd)
	tray := &systemTray{registered: true, taskbarCreated: 0xc001}
	if ok, _, err := setSubclass.Call(hwnd, windows.NewCallback(tray.callback), 1, 0); ok == 0 {
		t.Fatal("SetWindowSubclass", err)
	}
	send := user32.NewProc("SendMessageW")
	for _, event := range []struct{ msg, wp uintptr }{{wmClose, 0}, {wmSysCommand, scMinimize}} {
		showWindow.Call(hwnd, windows.SW_SHOWNOACTIVATE)
		if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible == 0 {
			t.Fatal("test window was not shown")
		}
		send.Call(hwnd, event.msg, event.wp, 0)
		if visible, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); visible != 0 {
			t.Fatal("window was not hidden")
		}
		if exists, _, _ := user32.NewProc("IsWindow").Call(hwnd); exists == 0 {
			t.Fatal("window was destroyed despite an active tray")
		}
	}
	tray.registered = false
	send.Call(hwnd, wmClose, 0, 0)
	if exists, _, _ := user32.NewProc("IsWindow").Call(hwnd); exists != 0 {
		t.Fatal("no-tray fallback swallowed WM_CLOSE")
	}
}
