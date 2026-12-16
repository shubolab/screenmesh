package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// The Windows WebView needs a secure context for WebCrypto (Apple RFB auth).
// Use a per-process URL on loopback. No public HTTP server, CORS or file serving.
type localUI struct {
	host, root   string
	html, viewer []byte
	commands     func(operation)
	events       func(http.ResponseWriter, *http.Request)
	mu           sync.Mutex
	session      *viewerSession
}
type operation struct {
	Op     string `json:"op"`
	ID     string `json:"id,omitempty"`
	Target string `json:"target,omitempty"`
	Allow  bool   `json:"allow"`
}

func nonce() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (ui *localUI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	if r.Host != ui.host || !strings.HasPrefix(r.URL.Path, ui.root) {
		http.NotFound(w, r)
		return
	}
	origin := r.Header.Get("Origin")
	if origin != "" && origin != "http://"+ui.host {
		http.Error(w, "forbidden", 403)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, ui.root)
	switch {
	case path == "" && r.Method == "GET":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(ui.html)
	case path == "viewer.js" && r.Method == "GET":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Write(ui.viewer)
	case path == "events" && r.Method == "GET":
		ui.events(w, r)
	case path == "command" && r.Method == "POST" && origin != "" && r.Header.Get("Content-Type") == "application/json":
		var cmd operation
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&cmd) != nil {
			http.Error(w, "bad command", 400)
			return
		}
		ui.commands(cmd)
		w.WriteHeader(204)
	case strings.HasPrefix(path, "desktop/") && r.Method == "GET" && origin != "":
		ui.mu.Lock()
		session := ui.session
		ui.mu.Unlock()
		if session == nil || session.path != path {
			http.NotFound(w, r)
			return
		}
		websocket.Server{Handler: session.serve}.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

type viewerSession struct {
	ctx           context.Context
	stop          context.CancelFunc
	path, address string
}

func (ui *localUI) clearViewer() {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	if ui.session != nil {
		ui.session.stop()
		ui.session = nil
	}
}

func (ui *localUI) newViewer(address string) (string, error) {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || addr.Port() == 0 || addr.Addr().String() != "127.0.0.1" || address != addr.String() {
		return "", fmt.Errorf("无效的屏幕共享地址")
	}
	ui.clearViewer()
	ui.mu.Lock()
	defer ui.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	ui.session = &viewerSession{ctx, cancel, "desktop/" + nonce(), address}
	return "ws://" + ui.host + ui.root + ui.session.path, nil
}

func (s *viewerSession) serve(ws *websocket.Conn) {
	ws.PayloadType = websocket.BinaryFrame
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(s.ctx, "tcp4", s.address)
	if err != nil {
		return
	}
	defer c.Close()
	stop := context.AfterFunc(s.ctx, func() { c.Close(); ws.SetDeadline(time.Now()) })
	defer stop()
	done := make(chan struct{}, 2)
	go func() { io.Copy(c, ws); done <- struct{}{} }()
	go func() { io.Copy(ws, c); done <- struct{}{} }()
	select {
	case <-done:
	case <-s.ctx.Done():
	}
	ws.SetDeadline(time.Now())
}
