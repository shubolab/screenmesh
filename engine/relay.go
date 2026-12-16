package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

const mtu = 1360
const maxFrame = 1500

const virtualHost = "10.239.85.1"
const virtualViewer = "10.239.85.2"

type frameStream struct {
	io.ReadWriteCloser
	mu                         sync.Mutex
	realtime                   bool
	sent, confirmed, discarded atomic.Uint64
	received, reported         uint64
}

func (f *frameStream) send(p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var buf [maxFrame + 2]byte
	if len(p) > maxFrame {
		return errors.New("frame too long")
	}
	binary.BigEndian.PutUint16(buf[:2], uint16(len(p)))
	copy(buf[2:], p)
	_, err := f.Write(buf[:len(p)+2])
	return err
}

// SSH can buffer many seconds of realtime media before its underlying
// writer blocks. Bound outstanding media per hop using consumption ACKs.
// This is negotiated only by 0.4.1 high-performance endpoints. Standard
// desktop traffic and native UDP take their normal paths.
const liveWindow = 192 << 10

func (f *frameStream) sendData(p []byte) (bool, error) {
	if f.realtime {
		limit := uint64(liveWindow)
		// Reserve a little headroom for small input and handshake packets.
		if len(p) <= 256 {
			limit += 16 << 10
		}
		for {
			prev := f.sent.Load()
			if prev+uint64(len(p)) > f.confirmed.Load()+limit {
				f.discarded.Add(1)
				return false, nil
			}
			if f.sent.CompareAndSwap(prev, prev+uint64(len(p))) {
				break
			}
		}
	}
	return true, f.send(p)
}
func (f *frameStream) consumed(n int) error {
	if !f.realtime {
		return nil
	}
	f.received += uint64(n)
	if f.received-f.reported < 12<<10 {
		return nil
	}
	f.reported = f.received
	var b [9]byte
	b[0] = 14
	binary.BigEndian.PutUint64(b[1:], f.reported)
	return f.send(b[:])
}
func (f *frameStream) ack(b []byte) {
	if !f.realtime || len(b) != 9 || b[0] != 14 {
		return
	}
	c := binary.BigEndian.Uint64(b[1:])
	if c > f.confirmed.Load() && c <= f.sent.Load() {
		f.confirmed.Store(c)
	}
}
func (f *frameStream) read(p []byte) (int, error) {
	if _, err := io.ReadFull(f, p[:2]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(p[:2]))
	if n < 1 || n > len(p) {
		return 0, errors.New("frame length")
	}
	_, err := io.ReadFull(f, p[:n])
	return n, err
}
func validData(p []byte) bool {
	return len(p) >= 32 && len(p) <= maxFrame && binary.LittleEndian.Uint32(p)-1 < 4
}

// Per-connection, one-use path probes. A successful return trip must also
// be confirmed over the authenticated SSH connection before switching.
func probe(secret []byte, n uint64) []byte {
	b := make([]byte, 12, 44)
	copy(b, "SMP2")
	binary.BigEndian.PutUint64(b[4:], n)
	m := hmac.New(sha256.New, secret)
	m.Write(b)
	return m.Sum(b)
}

type target struct {
	ap    netip.AddrPort
	until time.Time
	seq   uint64
}
type peer struct {
	frames          *frameStream
	secret          [32]byte
	pending, active atomic.Pointer[target]
}
type router struct {
	realtime bool
	sides    [2]atomic.Pointer[peer]
	udp      *net.UDPConn
	v6       *net.UDPConn
}

func (r *router) forward(i int, p []byte) {
	other := r.sides[1-i].Load()
	if other == nil {
		return
	}
	if dest := other.active.Load(); dest != nil && time.Now().Before(dest.until) {
		sock := r.udp
		if dest.ap.Addr().Is6() {
			sock = r.v6
		}
		if _, err := sock.WriteToUDPAddrPort(p, dest.ap); err == nil {
			return
		}
	}
	_, _ = other.frames.sendData(p)
}
func (r *router) attach(i int, c net.Conn) {
	defer c.Close()
	x := &peer{frames: &frameStream{ReadWriteCloser: c, realtime: r.realtime}}
	rand.Read(x.secret[:])
	if x.frames.send(x.secret[:]) != nil {
		return
	}
	prev := r.sides[i].Swap(x)
	if prev != nil {
		prev.frames.Close()
	}
	defer r.sides[i].CompareAndSwap(x, nil)
	var buf [maxFrame]byte
	var signalTime time.Time
	var fixed [18]byte
	for {
		n, e := x.frames.read(buf[:])
		if e != nil || r.sides[i].Load() != x {
			return
		}
		b := buf[:n]
		if n == 19 && b[0] == 10 {
			// Accept one fixed destination per authenticated SSH session.
			if signalTime.IsZero() {
				copy(fixed[:], b[1:])
			}
			if [18]byte(b[1:]) == fixed && time.Since(signalTime) > time.Second {
				signalTime = time.Now()
				r.signal6(b[1:])
			}
		} else if n == 1 && b[0] == 13 {
			x.frames.send([]byte{13, r.state(1 - i)})
		} else if n == 9 && b[0] == 9 {
			if a := x.pending.Load(); a != nil && a.seq == binary.BigEndian.Uint64(b[1:]) && time.Now().Before(a.until) {
				x.active.Store(a)
				b[0] = 12
				x.frames.send(b)
			}
		} else if n == 9 && b[0] == 14 {
			x.frames.ack(b)
		} else if validData(b) {
			if x.frames.consumed(n) != nil {
				return
			}
			r.forward(i, b)
		}
	}
}
func (r *router) serve(sock *net.UDPConn) error {
	var buf [2048]byte
	for {
		n, src, e := sock.ReadFromUDPAddrPort(buf[:])
		if e != nil {
			return e
		}
		p := buf[:n]
		now := time.Now()
		for i := range r.sides {
			x := r.sides[i].Load()
			if x == nil {
				continue
			}
			if n == 44 && string(p[:4]) == "SMP2" {
				seq := binary.BigEndian.Uint64(p[4:12])
				old := x.pending.Load()
				if (old == nil || seq > old.seq) && hmac.Equal(p, probe(x.secret[:], seq)) {
					x.pending.Store(&target{src, now.Add(7 * time.Second), seq})
					sock.WriteToUDPAddrPort(p, src)
					break
				}
			} else if validData(p) {
				if a := x.active.Load(); a != nil && a.ap == src && now.Before(a.until) {
					r.forward(i, p)
					break
				}
			}
		}
	}
}
func (r *router) start(listen string) error {
	a, e := net.ResolveUDPAddr("udp4", listen)
	if e != nil {
		return e
	}
	r.udp, e = net.ListenUDP("udp4", a)
	if e != nil {
		return e
	}
	r.udp.SetReadBuffer(4 << 20)
	r.udp.SetWriteBuffer(4 << 20)
	go func() {
		_ = r.serve(r.udp)
	}()
	return nil
}
