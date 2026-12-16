package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"github.com/hashicorp/yamux"
	"io"
	"net"
	"time"
)

type DeviceInfo struct {
	ID      string
	Name    string
	Chip    string
	Sharing bool
	High    bool
	Managed bool
	Stream  bool
	Fresh   bool
	Key     string
}
type Message struct {
	Op      string
	Self    DeviceInfo
	Dest    string
	Devices []DeviceInfo
	Error   string
	Port    int
	IPv6    string
	Slot    byte
}
type pipes struct {
	io.Reader
	io.Writer
	io.Closer
}

func muxConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.KeepAliveInterval = 12 * time.Second
	c.StreamOpenTimeout = 10 * time.Second
	c.StreamCloseTimeout = 10 * time.Second
	c.MaxStreamWindowSize = 4 << 20
	c.LogOutput = io.Discard
	return c
}
func put(w io.Writer, m Message) error {
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	if len(b) > 65535 {
		return errors.New("oversize")
	}
	buf := make([]byte, len(b)+2)
	binary.BigEndian.PutUint16(buf, uint16(len(b)))
	copy(buf[2:], b)
	_, e = w.Write(buf)
	return e
}
func get(r io.Reader) (m Message, err error) {
	var h [2]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	b := make([]byte, binary.BigEndian.Uint16(h[:]))
	if _, err = io.ReadFull(r, b); err != nil {
		return
	}
	err = json.Unmarshal(b, &m)
	return
}
func copyBoth(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) { io.Copy(dst, src); done <- struct{}{} }
	go cp(a, b)
	go cp(b, a)
	<-done
	a.SetDeadline(time.Now())
	b.SetDeadline(time.Now())
}
