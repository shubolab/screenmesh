package main

import (
	"os"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

type startupState struct {
	Enabled       bool   `json:"enabled"`
	Message       string `json:"message"`
	NeedsApproval bool   `json:"needsApproval"`
}

func startup(enabled *bool) startupState {
	exe, err := os.Executable()
	if err != nil {
		return startupState{Message: "无法获取 ScreenMesh 安装路径。"}
	}
	return loginItem(`Software\Microsoft\Windows\CurrentVersion`, exe, enabled)
}

func loginItem(base, exe string, enabled *bool) startupState {
	const name = "ScreenMesh"
	path := base + `\Run`
	legacy := `"` + exe + `"`
	command := legacy + " --background"
	isOurs := func(s string) bool {
		return strings.EqualFold(s, command) || strings.EqualFold(s, legacy)
	}
	var state startupState
	if enabled != nil {
		var err error
		var key registry.Key
		if *enabled {
			if len(utf16.Encode([]rune(command))) > 260 {
				return startupState{Message: "安装路径过长，请将 ScreenMesh 安装到较短的路径。"}
			}
			key, _, err = registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
			if err == nil {
				err = key.SetStringValue(name, command)
				key.Close()
			}
		} else {
			key, err = registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.SET_VALUE)
			if err == nil {
				var current string
				current, _, err = key.GetStringValue(name)
				if err == nil && isOurs(current) {
					err = key.DeleteValue(name)
				}
				key.Close()
			}
			if err == registry.ErrNotExist {
				err = nil
			}
		}
		if err != nil {
			state.Message = "无法更改启动项，请检查当前账户的权限。"
		}
	}

	// Read back the actual per-user registration, including after a failed write.
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	var value string
	if err == nil {
		value, _, err = key.GetStringValue(name)
		key.Close()
	}
	if err == registry.ErrNotExist {
		return state
	}
	if err != nil {
		return startupState{Message: "无法读取 Windows 启动项，请检查当前账户的权限。"}
	}
	state.Enabled = isOurs(value)
	// Task Manager can disable a Run entry separately. Only recognize known
	// disabled flags, and leave the user's Windows approval setting untouched.
	if state.Enabled {
		k, err := registry.OpenKey(registry.CURRENT_USER, base+`\Explorer\StartupApproved\Run`, registry.QUERY_VALUE)
		if err == nil {
			b, _, err := k.GetBinaryValue(name)
			k.Close()
			if err == nil && len(b) == 12 && (b[0] == 3 || b[0] == 7) {
				return startupState{NeedsApproval: true, Message: "请在 Windows 设置的「启动」中允许 ScreenMesh。"}
			}
		}
	}
	return state
}
