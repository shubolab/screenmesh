package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestEventFeedResume(t *testing.T) {
	var feed eventFeed
	first, resumed := feed.listen("")
	if resumed {
		t.Fatal("resumed new page")
	}
	feed.notify("config", true)
	feed.notify("online", true)
	if !strings.HasPrefix(string(<-first), "id: 1\ndata: ") {
		t.Fatal("missing event ID")
	}
	<-first
	feed.notify("reconnect", true)
	// The old HTTP handler may have written a frame the WebView never saw.
	<-first
	second, resumed := feed.listen("2")
	if !resumed {
		t.Fatal("could not resume a short interruption")
	}
	if _, ok := <-first; ok {
		t.Fatal("old subscriber remained active")
	}
	feed.notify("online", true)
	for i, event := range []string{"reconnect", "online"} {
		got := string(<-second)
		want := fmt.Sprintf("id: %d\ndata: {\"event\":\"%s\",\"value\":true}\n\n", i+3, event)
		if got != want {
			t.Fatalf("want %q got %q", want, got)
		}
	}
	if _, ok := feed.listen("4"); !ok || len(feed.messages) != 0 {
		t.Fatal("replayed events already received")
	}
}

func TestEventFeedBounded(t *testing.T) {
	var feed eventFeed
	feed.listen("")
	for i := 0; i <= len(feed.recent); i++ {
		feed.notify("online", i)
	}
	if _, resumed := feed.listen("1"); !resumed || len(feed.messages) != len(feed.recent) {
		t.Fatal("lost full replay window")
	}
	feed.notify("left", true)
	for _, last := range []string{"1", "0", "unknown", "9999", ""} {
		if _, resumed := feed.listen(last); resumed {
			t.Fatalf("resumed stale or invalid ID %q", last)
		}
	}
}

func TestStartupOperations(t *testing.T) {
	var query, disable, join operation
	if json.Unmarshal([]byte(`{"op":"startup"}`), &query) != nil || query.Enabled != nil {
		t.Fatal("query can change the login item")
	}
	if json.Unmarshal([]byte(`{"op":"startup","enabled":false}`), &disable) != nil || disable.Enabled == nil || *disable.Enabled {
		t.Fatal("unable to turn off the login item")
	}
	if json.Unmarshal([]byte(`{"op":"join","automatic":true}`), &join) != nil || !join.Automatic || join.Allow {
		t.Fatal("automatic join must not implicitly enable remote access")
	}
}
