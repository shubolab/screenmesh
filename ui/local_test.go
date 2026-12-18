package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestViewerScope(t *testing.T) {
	ui := &localUI{root: "/" + nonce() + "/"}
	srv := httptest.NewUnstartedServer(ui)
	defer srv.Close()
	ui.host = srv.Listener.Addr().String()
	srv.Start()
	for _, addr := range []string{"192.0.2.1:3389", "127.0.0.1:0", "127.0.0.2:5900", "127.0.0.1:5900/path"} {
		if _, err := ui.newViewer(addr); err == nil {
			t.Fatalf("accepted %s", addr)
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	connect, err := ui.newViewer(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer ui.clearViewer()
	for _, bad := range []string{"https://example.org", "http://localhost"} {
		if ws, err := websocket.Dial(connect, "", bad); err == nil {
			ws.Close()
			t.Fatal("accepted foreign origin")
		}
	}
	go func() {
		conn, e := ln.Accept()
		if e == nil {
			defer conn.Close()
			io.Copy(conn, conn)
		}
	}()
	ws, err := websocket.Dial(connect, "", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetDeadline(time.Now().Add(3 * time.Second))
	ws.PayloadType = websocket.BinaryFrame
	if _, err := ws.Write([]byte("RFB 003.889\n")); err != nil {
		t.Fatal(err)
	}
	var buf [12]byte
	if _, err := io.ReadFull(ws, buf[:]); err != nil || string(buf[:]) != "RFB 003.889\n" {
		t.Fatal("RFB proxy failed", err)
	}
	ui.clearViewer()
	if _, err := ws.Read(buf[:]); err == nil {
		t.Fatal("socket survived stop")
	}
	if ws, err := websocket.Dial(connect, "", srv.URL); err == nil {
		ws.Close()
		t.Fatal("stale viewer URL works")
	}
}

// Run with SCREENMESH_CHROME and the bundled viewer.js from package-windows.sh.
func TestSharedUI(t *testing.T) {
	if os.Getenv("SCREENMESH_CHROME") == "" {
		t.Skip("set SCREENMESH_CHROME")
	}
	page, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := os.ReadFile("viewer.bundle.js")
	if err != nil {
		t.Fatal(err)
	}
	ui := &localUI{root: "/" + nonce() + "/", html: []byte(strings.Replace(string(page), "<!--VIEWER-->", `<script type="module" src="viewer.js"></script>`, 1)), viewer: viewer}
	cmds := make(chan operation, 10)
	ui.commands = func(c operation) { cmds <- c }
	ui.events = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"event\":\"config\",\"value\":{\"name\":\"Test Windows\",\"chip\":\"x64\",\"version\":\"0.5.0\"}}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	srv := httptest.NewUnstartedServer(ui)
	defer srv.Close()
	ui.host = srv.Listener.Addr().String()
	srv.Start()
	addr := "127.0.0.1:5900"
	if os.Getenv("SCREENMESH_REAL_RFB") != "1" {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		addr = ln.Addr().String()
		go func() {
			conn, e := ln.Accept()
			if e != nil {
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(25 * time.Second))
			io.WriteString(conn, "RFB 003.889\n")
			io.CopyN(io.Discard, conn, 12)
			conn.Write([]byte{1, 30})
			io.Copy(io.Discard, conn)
		}()
	}
	url, err := ui.newViewer(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ui.clearViewer()
	cmd := exec.Command("node", "test.mjs", srv.URL+ui.root, url)
	output, err := cmd.CombinedOutput()
	t.Logf("%s", output)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"join", "startup", "startup", "autoConnect", "checkUpdate", "openRelease", "rdp", "tcp", "stop"} {
		select {
		case c := <-cmds:
			if c.Op != want {
				t.Fatalf("want %s got %s", want, c.Op)
			}
			if i == 0 && (c.Target != "demo@relay.example.com:2222" || c.Automatic) {
				t.Fatalf("unexpected target or automatic join: %+v", c)
			}
			if i == 1 && c.Enabled != nil || (i == 2 || i == 3) && (c.Enabled == nil || !*c.Enabled) {
				t.Fatalf("incorrect setting request: %+v", c)
			}
		default:
			t.Fatal("missing command", want)
		}
	}
}
