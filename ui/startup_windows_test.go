package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestEventReconnectKeepsEngine(t *testing.T) {
	engine := new(exec.Cmd)
	a := app{localUI: &localUI{}, process: engine}
	a.listen("")
	a.notify("config", true)
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, "GET", "/events", nil)
	req.Header.Set("Last-Event-ID", "1")
	cancel()
	a.subscribe(httptest.NewRecorder(), req)
	if a.process != engine || a.seq != 1 {
		t.Fatal("reconnecting WebView reset SSH or sent duplicate config")
	}
	a.command(operation{Op: "leave"})
	if a.process != nil {
		t.Fatal("explicit leave did not stop SSH")
	}
}

func TestWindowsLoginItem(t *testing.T) {
	// Never touch real login items or approval settings in tests.
	base := `Software\ScreenMesh-test-` + nonce()
	defer func() {
		for _, sub := range []string{`\Explorer\StartupApproved\Run`, `\Explorer\StartupApproved`, `\Explorer`, `\Run`, ""} {
			registry.DeleteKey(registry.CURRENT_USER, base+sub)
		}
	}()
	exe := `C:\Users\测试 用户\ScreenMesh.exe`
	on, off := true, false
	if state := loginItem(base, exe, nil); state != (startupState{}) {
		t.Fatal("enabled by default", state)
	}
	if state := loginItem(base, exe, &on); !state.Enabled || state.Message != "" {
		t.Fatal("could not register", state)
	}
	loginItem(base, `C:\other\ScreenMesh.exe`, &off)
	key, err := registry.OpenKey(registry.CURRENT_USER, base+`\Run`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	value, _, err := key.GetStringValue("ScreenMesh")
	key.Close()
	if err != nil || value != `"`+exe+`" --background` {
		t.Fatal("unexpected startup command", value, err)
	}
	key, err = registry.OpenKey(registry.CURRENT_USER, base+`\Run`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	err = key.SetStringValue("ScreenMesh", `"`+exe+`"`)
	key.Close()
	if err != nil || !loginItem(base, exe, nil).Enabled {
		t.Fatal("legacy login item was not recognized", err)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, base+`\Explorer\StartupApproved\Run`, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	blocked := make([]byte, 12)
	blocked[0] = 3
	err = k.SetBinaryValue("ScreenMesh", blocked)
	k.Close()
	if err != nil {
		t.Fatal(err)
	}
	if state := loginItem(base, exe, nil); state.Enabled || !state.NeedsApproval || state.Message == "" {
		t.Fatal("missed Windows startup restriction", state)
	}
	if state := loginItem(base, exe, &off); state != (startupState{}) {
		t.Fatal("could not unregister", state)
	}
}

func TestAutoConnectUsesLastSuccessfulPair(t *testing.T) {
	a := app{config: filepath.Join(t.TempDir(), "settings.json")}
	on := true
	a.command(operation{Op: "autoConnect", Enabled: &on})
	if a.settings.AutoConnect {
		t.Fatal("automatic connection without a saved destination")
	}
	a.settings = prefs{Target: "relay", Identity: "valid-key"}
	a.identity = "untested-key"
	a.command(operation{Op: "autoConnect", Enabled: &on})
	data, err := os.ReadFile(a.config)
	var saved prefs
	if err != nil || json.Unmarshal(data, &saved) != nil || !saved.AutoConnect || saved.Target != "relay" || saved.Identity != "valid-key" || saved.Allow {
		t.Fatalf("wrong automatic connection settings: %+v %v", saved, err)
	}
}
