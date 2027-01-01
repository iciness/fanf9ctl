//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestThemePreferenceRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ui.json")
	defer applyTheme("light")

	if got := loadThemePreference(path); got != "light" {
		t.Fatalf("missing preference default = %q, want light", got)
	}
	if err := saveThemePreference(path, "light"); err != nil {
		t.Fatalf("save light theme: %v", err)
	}
	if got := loadThemePreference(path); got != "light" {
		t.Fatalf("load saved light theme = %q, want light", got)
	}

	if err := saveThemePreference(path, "dark"); err != nil {
		t.Fatalf("save dark theme: %v", err)
	}
	if got := loadThemePreference(path); got != "dark" {
		t.Fatalf("load saved dark theme = %q, want dark", got)
	}

	applyTheme("light")
	if activeTheme != "light" || surface != lightTheme.surface || mint != lightTheme.accent {
		t.Fatalf("applyTheme(light) did not switch palette: theme=%q surface=%#x accent=%#x", activeTheme, surface, mint)
	}
	// 未知或损坏的偏好文件应退回默认的浅色主题，而不是报错退出。
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := loadThemePreference(path); got != "light" {
		t.Fatalf("fallback theme = %q, want light", got)
	}
}
