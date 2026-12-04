package core

import (
	"strings"
	"testing"
)

func TestResolveExportThemeAndRejectCycles(t *testing.T) {
	raw := `{"vars":{"a":"#010203","b":"a"},"colors":{"accent":"b"},"export":{"pageBg":"#050506","cardBg":"#0d0d10","infoBg":"#151518"}}`
	theme, err := ResolveExportTheme(raw)
	if err != nil {
		t.Fatal(err)
	}
	if theme.BodyBg != "#050506" || theme.ContainerBg != "#0d0d10" || theme.InfoBg != "#151518" {
		t.Fatalf("backgrounds: %#v", theme)
	}
	if !strings.Contains(theme.ThemeVars, "--accent: #010203;") {
		t.Fatalf("theme vars: %s", theme.ThemeVars)
	}
	circular := `{"vars":{"a":"b","b":"a"},"colors":{"accent":"a"},"export":{"pageBg":"","cardBg":"","infoBg":""}}`
	if _, err := ResolveExportTheme(circular); err == nil || !strings.Contains(err.Error(), "Circular variable reference") {
		t.Fatalf("cycle error: %v", err)
	}
}
