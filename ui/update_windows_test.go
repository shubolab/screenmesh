package main

import (
	"encoding/json"
	"os/exec"
	"testing"
	"testing/synctest"
	"time"
)

func TestUpdateResponse(t *testing.T) {
	for _, tc := range []struct{ body, state, tag string }{
		{`{"available":true,"tag":"v0.6.0-rc.2","version":"0.6.0-rc.2"}`, "available", "v0.6.0-rc.2"},
		{`{"available":true,"tag":"0.6.0","version":"0.6.0"}`, "available", "0.6.0"},
		{`{"available":false,"version":"","tag":"","error":""}`, "current", ""},
		{`{"available":false,"error":"检查失败"}`, "error", ""},
		{`{"available":true,"tag":"v0.6.0","version":"0.7.0"}`, "error", ""},
		{`{"available":true,"tag":"../elsewhere","version":"../elsewhere"}`, "error", ""},
		{`{"available":true,"tag":"v0.6.0?x","version":"0.6.0?x"}`, "error", ""},
		{`{}`, "error", ""},
		{"", "error", ""},
	} {
		result := parseUpdate([]byte(tc.body))
		if result.State != tc.state || result.tag != tc.tag || result.State == "error" && result.Message == "" {
			t.Errorf("%q: unexpected result %+v", tc.body, result)
		}
	}
	data, err := json.Marshal(parseUpdate([]byte(`{"available":true,"tag":"v1.0.0","version":"1.0.0"}`)))
	if err != nil || string(data) != `{"state":"available","version":"1.0.0"}` {
		t.Fatalf("unexpected UI payload %q (%v)", data, err)
	}
}

func TestUpdateSchedule(t *testing.T) {
	// An empty app directory exercises subprocess failure without contacting GitHub.
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		session := new(exec.Cmd)
		a := app{dir: dir, process: session}
		expect := func(events uint64) {
			t.Helper()
			synctest.Wait()
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.seq != events || a.updateState.State != "error" || a.process != session {
				t.Fatalf("after %d events want %d events and active SSH; status %+v", a.seq, events, a.updateState)
			}
		}
		a.mu.Lock()
		a.checkUpdate()
		a.checkUpdate()
		a.mu.Unlock()
		expect(2)
		time.Sleep(23 * time.Hour)
		expect(2)
		time.Sleep(time.Hour)
		expect(4)
		a.mu.Lock()
		a.stopUpdates()
		a.checkUpdate()
		a.mu.Unlock()
		time.Sleep(25 * time.Hour)
		expect(4)
	})
}
