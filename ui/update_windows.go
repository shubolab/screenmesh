package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Owned by app.mu. This worker is independent of the live SSH subprocess.
type updateChecker struct {
	updateState  updateStatus
	updateTimer  *time.Timer
	updateCancel context.CancelFunc
	updatesDone  bool
}

type updateStatus struct {
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
	Message string `json:"message,omitempty"`
	tag     string
}

var releaseTag = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$`)

func parseUpdate(out []byte) updateStatus {
	var result struct {
		Available *bool
		Version   string
		Tag       string
		Error     string
	}
	failed := updateStatus{State: "error", Message: "无法检查更新，请稍后重试。"}
	if json.Unmarshal(out, &result) != nil || result.Available == nil {
		return failed
	}
	if result.Error != "" {
		return updateStatus{State: "error", Message: result.Error}
	}
	if !*result.Available {
		return updateStatus{State: "current"}
	}
	if len(result.Tag) > 96 || !releaseTag.MatchString(result.Tag) || strings.TrimPrefix(result.Tag, "v") != result.Version {
		return failed
	}
	return updateStatus{State: "available", Version: result.Version, tag: result.Tag}
}

// Called with app.mu held after the initial config, on demand, or by the timer.
func (a *app) checkUpdate() {
	if a.updatesDone || a.updateCancel != nil {
		return
	}
	if a.updateTimer != nil {
		a.updateTimer.Stop()
		a.updateTimer = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	a.updateCancel = cancel
	a.updateState = updateStatus{State: "checking"}
	a.notify("update", a.updateState)
	go func() {
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(a.dir, "Helpers", "ScreenMeshEngine.exe"), "check-update", version)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		data, err := cmd.Output()
		if err != nil {
			data = nil
		}
		status := parseUpdate(data)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.updateCancel = nil
		if a.updatesDone {
			return
		}
		a.updateState = status
		a.notify("update", status)
		var timer *time.Timer
		timer = time.AfterFunc(24*time.Hour, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.updateTimer == timer {
				a.checkUpdate()
			}
		})
		a.updateTimer = timer
	}()
}

func (a *app) stopUpdates() {
	a.updatesDone = true
	if a.updateTimer != nil {
		a.updateTimer.Stop()
	}
	if a.updateCancel != nil {
		a.updateCancel()
	}
}

func (a *app) openRelease() {
	if a.updateState.State != "available" {
		return
	}
	// Only the validated tag retained by the host may select a release.
	url := "https://github.com/vibecodingworks/screenmesh/releases/tag/" + a.updateState.tag
	if windows.ShellExecute(0, ptr("open"), ptr(url), nil, nil, windows.SW_SHOWNORMAL) != nil {
		a.notify("error", "无法在浏览器中打开 ScreenMesh 发布页。")
	}
}
