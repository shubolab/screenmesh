package main

import "testing"

func TestDesktopPolicy(t *testing.T) {
	mac := DeviceInfo{Platform: "darwin"}
	windows := DeviceInfo{Platform: "windows"}
	legacy, unknown := DeviceInfo{}, DeviceInfo{Platform: "unknown"}
	for _, tc := range []struct {
		host, viewer DeviceInfo
		valid        []string
	}{
		{mac, mac, []string{"tcp", "udp", "stream"}},
		{mac, windows, []string{"tcp"}},
		{legacy, windows, []string{"tcp"}},
		{mac, legacy, []string{"tcp", "udp", "stream"}},
		{windows, mac, []string{"rdp"}},
		{windows, windows, []string{"rdp"}},
		{windows, legacy, nil}, {unknown, mac, nil}, {windows, unknown, nil}, {mac, unknown, nil},
	} {
		for _, op := range []string{"rdp", "tcp", "stream", "udp", "other", ""} {
			want := false
			for _, allowed := range tc.valid {
				if op == allowed {
					want = true
				}
			}
			if tc.host.accepts(tc.viewer, op) != want {
				t.Fatalf("viewer %q host %q mode %q want %v", tc.viewer.Platform, tc.host.Platform, op, want)
			}
		}
	}
	if windows.desktopAddress() != "127.0.0.1:3389" || mac.desktopAddress() != "127.0.0.1:5900" || unknown.desktopAddress() != "" {
		t.Fatal("unexpected destination")
	}
}
