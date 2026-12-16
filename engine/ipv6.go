package main

import (
	"net"
	"net/netip"
	"time"
)

// Only announce a globally routed, unicast IPv6 address. Do not send
// unsolicited UDP to private, multicast, loopback, or low-port endpoints.
func global6(a netip.Addr) bool {
	return a.Is6() && !a.Is4In6() && a.IsGlobalUnicast() && a.As16()[0]&0xe0 == 0x20 &&
		!netip.MustParsePrefix("2001:db8::/32").Contains(a) && a.Zone() == ""
}
func good6(p netip.AddrPort) bool { return global6(p.Addr()) && p.Port() >= 1024 }
func (r *router) listen6(bind string) string {
	if bind == "127.0.0.1" {
		return ""
	}
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		own := bind == "0.0.0.0"
		var candidates []netip.Addr
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			if p.Addr().String() == bind {
				own = true
			}
			if global6(p.Addr()) {
				candidates = append(candidates, p.Addr())
			}
		}
		if !own {
			continue
		}
		for _, a := range candidates {
			s, e := net.ListenUDP("udp6", net.UDPAddrFromAddrPort(netip.AddrPortFrom(a, r.udp.LocalAddr().(*net.UDPAddr).AddrPort().Port())))
			if e != nil {
				continue
			}
			r.v6 = s
			s.SetReadBuffer(4 << 20)
			s.SetWriteBuffer(4 << 20)
			go r.serve(s)
			return s.LocalAddr().String()
		}
	}
	return ""
}
func (r *router) close() {
	r.udp.Close()
	if r.v6 != nil {
		r.v6.Close()
	}
}
func (r *router) signal6(data []byte) {
	if r.v6 == nil || len(data) != 18 {
		return
	}
	var endpoint netip.AddrPort
	if endpoint.UnmarshalBinary(data) != nil || !good6(endpoint) {
		return
	}
	// One small packet from the relay port opens the return path through
	// stateful IPv6 firewalls. No data forwarding until the signed probe
	// has made a full round trip and been confirmed back over SSH.
	r.v6.WriteToUDPAddrPort([]byte("SM6!"), endpoint)
}
func (r *router) state(i int) byte {
	p := r.sides[i].Load()
	if p != nil {
		if a := p.active.Load(); a != nil && time.Now().Before(a.until) {
			if a.ap.Addr().Is6() {
				return 6
			}
			return 4
		}
	}
	return 0
}
