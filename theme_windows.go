//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type themePalette struct {
	bg, surface, raised, field, rule uint32
	text, muted                      uint32
	accent, accentHover, accentDeep  uint32
	warm, danger, hover              uint32
}

// 蓝色主题：深色使用偏天蓝的浅蓝强调色，并配深海蓝背景与选中底色。
var darkTheme = themePalette{
	bg: coolColor(0x0B1220), surface: coolColor(0x111B2E), raised: coolColor(0x1B2A42),
	field: coolColor(0x0C1525), rule: coolColor(0x243A5A),
	text: coolColor(0xF1F6FF), muted: coolColor(0x9DB1CC),
	accent: coolColor(0x7CC4FF), accentHover: coolColor(0x9AD3FF), accentDeep: coolColor(0x163A5F),
	warm: coolColor(0xFFAE76), danger: coolColor(0xFF8A93), hover: coolColor(0x1E3250),
}

// 浅色主题以浅蓝白为背景，强调色用足够深的中蓝以保证按钮与浅蓝底上的文字对比度。
var lightTheme = themePalette{
	bg: coolColor(0xF2F7FD), surface: coolColor(0xFFFFFF), raised: coolColor(0xE7F0FB),
	field: coolColor(0xF5F9FF), rule: coolColor(0xD5E3F4),
	text: coolColor(0x16263C), muted: coolColor(0x5F738C),
	accent: coolColor(0x1F63D6), accentHover: coolColor(0x1852B8), accentDeep: coolColor(0xE4EEFF),
	warm: coolColor(0xB45712), danger: coolColor(0xC03945), hover: coolColor(0xDEECFB),
}

var (
	ink         uint32
	surface     uint32
	raised      uint32
	field       uint32
	rule        uint32
	textMain    uint32
	soft        uint32
	mint        uint32
	deepMint    uint32
	apricot     uint32
	dangerText  uint32
	hover       uint32
	accentHover uint32
	activeTheme = "light"
)

func applyTheme(name string) {
	p := lightTheme
	if name == "dark" {
		p = darkTheme
	} else {
		name = "light"
	}
	ink, surface, raised, field = p.bg, p.surface, p.raised, p.field
	rule, textMain, soft = p.rule, p.text, p.muted
	mint, accentHover, deepMint = p.accent, p.accentHover, p.accentDeep
	apricot, dangerText, hover = p.warm, p.danger, p.hover
	activeTheme = name
}

func init() { applyTheme("light") }

type uiPreferences struct {
	Theme string `json:"theme"`
}

// loadThemePreference 读取已保存的主题；没有有效偏好时默认使用浅色。
func loadThemePreference(path string) string {
	raw, err := os.ReadFile(path)
	if err == nil {
		var p uiPreferences
		if json.Unmarshal(raw, &p) == nil && (p.Theme == "light" || p.Theme == "dark") {
			return p.Theme
		}
	}
	return "light"
}

func saveThemePreference(path, theme string) error {
	if path == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(uiPreferences{Theme: theme}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func (g *guiApp) setTheme(name string) {
	if name != "light" && name != "dark" {
		return
	}
	if name == activeTheme {
		return
	}
	applyTheme(name)
	if g.themePath != "" {
		if err := saveThemePreference(g.themePath, name); err != nil {
			uiLog("保存主题失败: %v", err)
		}
	}
	if g.hwnd != 0 {
		pInvalidateRect.Call(g.hwnd, 0, 0)
	}
}
