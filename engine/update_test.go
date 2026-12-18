//go:build darwin || windows

package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (rt releaseTransport) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func releaseReply(code int, body, location string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {location}}}
}

func releaseJSON(tag string, draft, preview bool) string {
	return fmt.Sprintf(`{"tag_name":%q,"html_url":%q,"draft":%t,"prerelease":%t}`, tag, tagURL+tag, draft, preview)
}

func TestUpdateChannels(t *testing.T) {
	for _, tc := range []struct{ current, want string }{
		{"0.4.2", "v0.4.10"},
		{"v0.4.10", ""},
		{"0.4.10-local.2", "v0.4.10"},
		{"0.5.0-local", ""},
		{"0.5.0-local.2", ""},
		{"0.5.0-rc.2", "0.5.0-rc.10"},
		{"0.5.0-rc.10", ""},
		{"v0.5.0", ""},
		{"0.4.10-rc.4", "0.5.0-rc.10"},
	} {
		got := checkUpdate(tc.current, releaseTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != releasesAPI || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
				t.Fatal("unexpected request", r)
			}
			if _, ok := r.Context().Deadline(); !ok {
				t.Fatal("missing request deadline")
			}
			body := "[" + strings.Join([]string{
				releaseJSON("v0.9.0", true, false), // draft
				releaseJSON("0.5.0-rc.10", false, true),
				releaseJSON("v0.4.10", false, false),
				releaseJSON("0.4.11", false, true),       // GitHub flag still excludes this on stable
				releaseJSON("v0.5.0-rc.4", false, false), // tag itself is a preview
				releaseJSON("v0.4.2", false, false),
			}, ",") + "]"
			return releaseReply(200, body, ""), nil
		}))
		want := updateResult{Available: tc.want != "", Tag: tc.want, Version: strings.TrimPrefix(tc.want, "v")}
		if got != want {
			t.Errorf("%s: got %+v, want %+v", tc.current, got, want)
		}
	}
}

func TestUpdateTagValidation(t *testing.T) {
	for _, tag := range []string{"", "dev", "v1", "v1.2", "v01.2.3", "v1.2.3-rc.03", "vv1.2.3", "v1.2.3+build", "1.0.1..", "v1.2.3#other", "v1.0.0/../../other", "https://example.com", "1.2.3?x", "v1.2.3-" + strings.Repeat("x", 96)} {
		if releaseVersion(tag) != "" {
			t.Errorf("accepted invalid tag %q", tag)
		}
	}
	got := checkUpdate("dev", releaseTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid local version should not issue a request")
		return nil, nil
	}))
	if got.Error == "" || got.Available {
		t.Errorf("invalid current version: %+v", got)
	}
}

func TestUpdateRejectIncompleteOrRedirectedResults(t *testing.T) {
	for _, resp := range []*http.Response{
		releaseReply(302, "", "https://example.org/other"),
		releaseReply(200, "[]", ""),
		releaseReply(200, "not JSON", ""),
		releaseReply(200, `[{"tag_name":"v1.0.0"}]`, ""),
		releaseReply(200, "["+strings.ReplaceAll(releaseJSON("v1.0.0", false, false), tagURL, "https://example.org/")+"]", ""),
		releaseReply(200, "["+releaseJSON("v1.0.0", false, false)+"]"+strings.Repeat(" ", maxReleaseBytes), ""),
	} {
		got := checkUpdate("0.4.0", releaseTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != releasesAPI {
				t.Fatal("followed API redirect", r.URL)
			}
			return resp, nil
		}))
		if got.Error == "" || got.Available || got.Tag != "" {
			t.Errorf("unexpected partial result: %+v", got)
		}
	}
}

func TestUpdateQuotaFallback(t *testing.T) {
	const feed = `<feed xmlns="http://www.w3.org/2005/Atom"><entry><link href="` + tagURL + `v1.0.0-rc.1"/></entry><entry><link href="https://example.com/releases/tag/v9.0.0"/></entry></feed>`
	for _, tc := range []struct {
		current  string
		endpoint string
		response *http.Response
		want     string
	}{
		{"0.4.0-local.2", "/latest", releaseReply(302, "", tagURL+"v0.4.0"), "v0.4.0"},
		{"0.4.0", "/latest", releaseReply(302, "", tagURL+"v0.4.1"), "v0.4.1"},
		{"0.4.0", "/latest", releaseReply(302, "", tagURL+"v0.5.0-rc.1"), ""},
		{"0.4.0", "/latest", releaseReply(302, "", "https://example.com/releases/tag/v0.4.1"), ""},
		{"0.4.0", "/latest", releaseReply(302, "", tagURL+"v0.4.1/../redirect"), ""},
		{"0.4.0-rc.2", ".atom", releaseReply(200, feed, ""), "v1.0.0-rc.1"},
		{"0.4.0-rc.2", ".atom", releaseReply(200, "<feed/>", ""), ""},
		{"0.4.0-rc.2", ".atom", releaseReply(503, "", ""), ""},
	} {
		requests := 0
		got := checkUpdate(tc.current, releaseTransport(func(r *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 && r.URL.String() == releasesAPI {
				return releaseReply(403, "", ""), nil
			}
			if requests != 2 || r.URL.String() != releasesURL+tc.endpoint {
				t.Fatal("unexpected fallback request", r.URL)
			}
			return tc.response, nil
		}))
		if requests != 2 || got.Tag != tc.want || (got.Error == "") != (tc.want != "") {
			t.Errorf("fallback %s: %+v, want tag %q", tc.current, got, tc.want)
		}
	}
}
