//go:build darwin || windows

package main

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	releasesAPI     = "https://api.github.com/repos/vibecodingworks/screenmesh/releases?per_page=100"
	releasesURL     = "https://github.com/vibecodingworks/screenmesh/releases"
	tagURL          = releasesURL + "/tag/"
	maxReleaseBytes = 2 << 20
)

type updateResult struct {
	Available bool   `json:"available"`
	Version   string `json:"version"`
	Tag       string `json:"tag"`
	Error     string `json:"error"`
}

// Match the tag grammar in release.yml. semver alone accepts shortened
// versions and build metadata, neither of which we publish.
var releaseTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)

func releaseVersion(tag string) string {
	if len(tag) > 96 || !releaseTag.MatchString(tag) {
		return ""
	}
	v := "v" + strings.TrimPrefix(tag, "v")
	if !semver.IsValid(v) {
		return ""
	}
	return v
}

func checkUpdate(current string, transport http.RoundTripper) updateResult {
	version := releaseVersion(current)
	if version == "" {
		return updateResult{Error: "无法识别当前版本，请前往 GitHub 查看发布记录。"}
	}
	// Local test builds follow stable releases, including the final release
	// of their own base version. Only preview builds opt into newer previews.
	pre := semver.Prerelease(version)
	preview := pre != "" && pre != "-local" && !strings.HasPrefix(pre, "-local.")
	client := &http.Client{
		Transport:     transport,
		Timeout:       7 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	tags := publishedTags(client, preview)
	best, bestTag := "", ""
	for _, tag := range tags {
		v := releaseVersion(tag)
		if v == "" || !preview && semver.Prerelease(v) != "" {
			continue
		}
		if semver.Compare(v, best) > 0 {
			best, bestTag = v, tag
		}
	}
	if best == "" {
		return updateResult{Error: "无法从 GitHub 确认最新版本，请稍后重试。"}
	}
	if semver.Compare(best, version) <= 0 {
		return updateResult{}
	}
	return updateResult{Available: true, Version: strings.TrimPrefix(best, "v"), Tag: bestTag}
}

func releaseData(resp *http.Response) []byte {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseBytes+1))
	if err != nil || len(body) > maxReleaseBytes {
		return nil
	}
	return body
}

func publishedTags(client *http.Client, preview bool) []string {
	resp, err := client.Get(releasesAPI)
	if err != nil {
		return publicTags(client, preview)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return publicTags(client, preview)
	}
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var releases []struct {
		Tag     string `json:"tag_name"`
		URL     string `json:"html_url"`
		Draft   *bool  `json:"draft"`
		Preview *bool  `json:"prerelease"`
	}
	if json.Unmarshal(releaseData(resp), &releases) != nil {
		return nil
	}
	var tags []string
	for _, r := range releases {
		if r.Draft == nil || r.Preview == nil || r.Tag == "" || r.URL != tagURL+r.Tag {
			return nil
		}
		if !*r.Draft && (preview || !*r.Preview) {
			tags = append(tags, r.Tag)
		}
	}
	return tags
}

// Shared public IPs can exhaust the anonymous REST quota. GitHub's latest
// redirect identifies the stable release, while the public Atom feed also
// includes previews. Never follow a redirect or open a URL from the feed.
func publicTags(client *http.Client, preview bool) []string {
	endpoint := releasesURL + "/latest"
	if preview {
		endpoint = releasesURL + ".atom"
	}
	resp, err := client.Get(endpoint)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if !preview {
		if resp.StatusCode == http.StatusFound {
			if tag, ok := strings.CutPrefix(resp.Header.Get("Location"), tagURL); ok {
				return []string{tag}
			}
		}
		return nil
	}
	var feed struct {
		XMLName xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
		Links   []struct {
			Href string `xml:"href,attr"`
		} `xml:"entry>link"`
	}
	if resp.StatusCode != http.StatusOK || xml.Unmarshal(releaseData(resp), &feed) != nil {
		return nil
	}
	var tags []string
	for _, link := range feed.Links {
		if tag, ok := strings.CutPrefix(link.Href, tagURL); ok {
			tags = append(tags, tag)
		}
	}
	return tags
}
