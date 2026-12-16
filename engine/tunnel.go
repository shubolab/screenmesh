//go:build darwin || smtest

package main

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// The datagram transport can be replaced without tearing down the interface.
type link struct {
	frames                     *frameStream
	paths                      [2]*net.UDPConn
	lastAck                    atomic.Int64
	chosen                     atomic.Int32
	other                      atomic.Int32
	seq                        atomic.Uint64
	secret                     [32]byte
	stop                       chan struct{}
	udpTx, udpRx, sshTx, sshRx atomic.Uint64
}

func (l *link) direct() bool {
	return time.Since(time.Unix(0, l.lastAck.Load())) < 5500*time.Millisecond
}
func (l *link) family() int32 {
	if !l.direct() {
		return 0
	}
	if l.chosen.Load() == 1 {
		return 6
	}
	return 4
}
func (l *link) send(b []byte) error {
	if l.direct() {
		if s := l.paths[l.chosen.Load()]; s != nil {
			if _, e := s.Write(b); e == nil {
				l.udpTx.Add(uint64(len(b)))
				return nil
			}
		}
	}
	sent, err := l.frames.sendData(b)
	if sent && err == nil {
		l.sshTx.Add(uint64(len(b)))
	}
	return err
}

func (l *link) probes() {
	// IPv6 needs no router port mapping when both ends can open a UDP path.
	// Prefer a working path over switching between families.
	for {
		if l.direct() {
			idx := l.chosen.Load()
			l.ping(int(idx))
		} else {
			if s := l.paths[1]; s != nil {
				ap := s.LocalAddr().(*net.UDPAddr).AddrPort()
				if good6(ap) {
					b, _ := ap.MarshalBinary()
					l.frames.send(append([]byte{10}, b...))
					// Either side may have signalled before the return path
					// opened. Retry during setup, then keep a validated path.
					for _, delay := range []time.Duration{125, 225, 340} {
						if l.direct() {
							break
						}
						l.ping(1)
						if !l.wait(delay * time.Millisecond) {
							return
						}
					}
				}
			}
			if !l.direct() {
				l.ping(0)
			}
		}
		if l.frames.send([]byte{13}) != nil {
			return
		}
		if !l.wait(1800 * time.Millisecond) {
			return
		}
	}
}
func (l *link) wait(d time.Duration) bool {
	select {
	case <-l.stop:
		return false
	case <-time.After(d):
		return true
	}
}
func (l *link) ping(idx int) {
	s := l.paths[idx]
	if s == nil {
		return
	}
	id := (l.seq.Add(1) << 1) | uint64(idx)
	s.Write(probe(l.secret[:], id))
}
func (l *link) receiveUDP(b *tunnelBind, idx int) {
	sock := l.paths[idx]
	var data [2048]byte
	for {
		n, e := sock.Read(data[:])
		if e != nil {
			if !l.wait(350 * time.Millisecond) {
				return
			}
			continue
		}
		p := data[:n]
		if n == 44 && string(p[:4]) == "SMP2" {
			seq := binary.BigEndian.Uint64(p[4:12])
			if seq&1 == uint64(idx) && seq>>1 == l.seq.Load() && hmac.Equal(p, probe(l.secret[:], seq)) {
				var ack [9]byte
				ack[0] = 9
				binary.BigEndian.PutUint64(ack[1:], seq)
				if l.frames.send(ack[:]) != nil {
					return
				}
			}
		} else if validData(p) {
			l.udpRx.Add(uint64(n))
			b.accept(p)
		}
	}
}

type tunnelBind struct {
	realtime bool
	route    atomic.Pointer[link]
	received chan []byte
	mu       sync.Mutex
	stop     chan struct{}
}

func newBind() *tunnelBind                 { return &tunnelBind{received: make(chan []byte, 128)} }
func (b *tunnelBind) BatchSize() int       { return 1 }
func (b *tunnelBind) SetMark(uint32) error { return nil }
func (b *tunnelBind) ParseEndpoint(s string) (conn.Endpoint, error) {
	return conn.NewStdNetBind().ParseEndpoint(s)
}
func (b *tunnelBind) Open(uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stop != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	stop := make(chan struct{})
	b.stop = stop
	ap := netip.MustParseAddrPort("127.0.0.1:65526")
	fn := func(p [][]byte, sizes []int, eps []conn.Endpoint) (int, error) {
		select {
		case <-stop:
			return 0, net.ErrClosed
		case data := <-b.received:
			sizes[0] = copy(p[0], data)
			eps[0] = &conn.StdNetEndpoint{AddrPort: ap}
			return 1, nil
		}
	}
	return []conn.ReceiveFunc{fn}, 65526, nil
}
func (b *tunnelBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stop != nil {
		close(b.stop)
		b.stop = nil
	}
	return nil
}
func (b *tunnelBind) Send(pkts [][]byte, ep conn.Endpoint) error {
	if l := b.route.Load(); l != nil {
		for _, p := range pkts {
			if e := l.send(p); e != nil {
				return e
			}
		}
	}
	return nil
}
func (b *tunnelBind) accept(p []byte) {
	if validData(p) {
		select {
		case b.received <- append([]byte(nil), p...):
		default:
		}
	}
}
func (b *tunnelBind) attach(channel net.Conn, endpoint string, v6 ...string) (*link, error) {
	l := &link{frames: &frameStream{ReadWriteCloser: channel, realtime: b.realtime}, stop: make(chan struct{})}
	l.other.Store(-1)
	channel.SetReadDeadline(time.Now().Add(10 * time.Second))
	n, err := l.frames.read(l.secret[:])
	channel.SetReadDeadline(time.Time{})
	if err != nil || n != 32 {
		channel.Close()
		return nil, fmt.Errorf("UDP 配对失败")
	}
	if endpoint != "" {
		if remote, e := net.ResolveUDPAddr("udp4", endpoint); e == nil {
			l.paths[0], _ = net.DialUDP("udp4", nil, remote)
		}
	}
	if len(v6) > 0 {
		if ap, e := netip.ParseAddrPort(v6[0]); e == nil && good6(ap) {
			l.paths[1], _ = net.DialUDP("udp6", nil, net.UDPAddrFromAddrPort(ap))
		}
	}
	b.route.Store(l)
	for i, s := range l.paths {
		if s != nil {
			s.SetReadBuffer(2 << 20)
			go l.receiveUDP(b, i)
		}
	}
	go l.probes()
	go func() {
		defer channel.Close()
		defer func() {
			close(l.stop)
			b.route.CompareAndSwap(l, nil)
			for _, s := range l.paths {
				if s != nil {
					s.Close()
				}
			}
		}()
		var data [maxFrame]byte
		for {
			n, e := l.frames.read(data[:])
			if e != nil {
				return
			}
			switch {
			case n == 9 && data[0] == 12:
				seq := binary.BigEndian.Uint64(data[1:9])
				idx := int32(seq & 1)
				// The server confirms the exact signed return probe over
				// this ordered SSH channel. A retry can already be in flight.
				if latest := l.seq.Load(); seq>>1 <= latest && latest-(seq>>1) <= 1 && l.paths[idx] != nil {
					l.chosen.Store(idx)
					l.lastAck.Store(time.Now().UnixNano())
				}
			case n == 2 && data[0] == 13:
				l.other.Store(int32(data[1]))
			case n == 9 && data[0] == 14:
				l.frames.ack(data[:n])
			case validData(data[:n]):
				if l.frames.consumed(n) != nil {
					return
				}
				l.sshRx.Add(uint64(n))
				b.accept(data[:n])
			}
		}
	}()
	return l, nil
}

// Filter incoming IPv4 packets before they reach macOS. Only allow screen
// sharing traffic between the two fixed addresses. No LAN routing.
type restricted struct {
	tun.Device
	local, remote [4]byte
	host          bool
}

func allowed(p []byte, src, dst [4]byte, host bool) bool {
	if len(p) < 24 || p[0] != 0x45 || [4]byte(p[12:16]) != src || [4]byte(p[16:20]) != dst {
		return false
	}
	if binary.BigEndian.Uint16(p[6:8])&0x1fff != 0 {
		return p[9] == 17
	}
	a := binary.BigEndian.Uint16(p[20:])
	z := binary.BigEndian.Uint16(p[22:])
	switch p[9] {
	case 6:
		return host && z == 5900 || !host && a == 5900 && len(p) >= 40 && p[33]&0x02 == 0 || !host && a == 5900 && len(p) >= 40 && p[33]&0x10 != 0
	case 17:
		return z >= 5900 && z <= 5902 || a >= 5900 && a <= 5902 && z >= 49152
	}
	return false
}

// Only screen-sharing traffic should enter the tunnel. Local services
// may otherwise try to discover devices on a newly created interface.
func (t *restricted) Read(bufs [][]byte, sizes []int, off int) (int, error) {
	for {
		count, e := t.Device.Read(bufs, sizes, off)
		passed := 0
		for i := 0; i < count; i++ {
			pkt := bufs[i][off : off+sizes[i]]
			if !allowed(pkt, t.local, t.remote, !t.host) {
				continue
			}
			if passed != i {
				copy(bufs[passed][off:], pkt)
				sizes[passed] = len(pkt)
			}
			passed++
		}
		if passed > 0 || e != nil || count == 0 {
			return passed, e
		}
	}
}
func (t *restricted) Write(bufs [][]byte, off int) (int, error) {
	for i, v := range bufs {
		if len(v) > off && allowed(v[off:], t.remote, t.local, t.host) {
			if _, e := t.Device.Write(bufs[i:i+1], off); e != nil {
				return i, e
			}
		}
	}
	return len(bufs), nil
}
func ips(role string) (string, string) {
	if role == "host" {
		return virtualHost, virtualViewer
	}
	return virtualViewer, virtualHost
}

// The system may keep a media socket alive for minutes after the viewer
// disconnects. New calls use another /30 so old media stays out of them.
var slotBase = func() uint32 { var b [1]byte; rand.Read(b[:]); return uint32(b[0]) }()
var slotCounter atomic.Uint32

func nextSlot() byte { return byte((slotBase+slotCounter.Add(1))%63) + 1 }
func slotIPs(role string, slot byte) (string, string) {
	if slot == 0 {
		return ips(role)
	}
	first := int(slot)*4 + 1
	host, viewer := fmt.Sprintf("10.239.85.%d", first), fmt.Sprintf("10.239.85.%d", first+1)
	if role == "host" {
		return host, viewer
	}
	return viewer, host
}
func startTunnel(t tun.Device, b *tunnelBind, private []byte, remoteKey, role string) (*device.Device, error) {
	return startTunnelSlot(t, b, private, remoteKey, role, 0)
}
func startTunnelSlot(t tun.Device, b *tunnelBind, private []byte, remoteKey, role string, slot byte) (*device.Device, error) {
	remote, err := hex.DecodeString(remoteKey)
	if err != nil || len(remote) != 32 {
		t.Close()
		return nil, fmt.Errorf("无效的设备公钥")
	}
	local, peer := slotIPs(role, slot)
	iface := &restricted{t, netip.MustParseAddr(local).As4(), netip.MustParseAddr(peer).As4(), role == "host"}
	d := device.NewDevice(iface, b, device.NewLogger(device.LogLevelError, role))
	config := fmt.Sprintf("private_key=%x\npublic_key=%x\nallowed_ip=%s/32\nendpoint=127.0.0.1:65526\npersistent_keepalive_interval=0\n", private, remote, peer)
	if err := d.IpcSet(config); err != nil {
		d.Close()
		return nil, err
	}
	if err := d.Up(); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}
