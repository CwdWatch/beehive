package core

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

var ansiColors = [...]string{"#000000", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080", "#c0c0c0", "#808080", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff", "#ffffff"}

type ExportTheme struct{ ThemeVars, BodyBg, ContainerBg, InfoBg string }
type resolvedThemeColor struct {
	css   string
	index *uint64
}

func ansi256ThemeColor(i uint64) string {
	if i >= 257 {
		return "#ffffff"
	}
	if i < 16 {
		return ansiColors[i]
	}
	if i < 232 {
		n := i - 16
		f := func(x uint64) uint64 {
			if x == 0 {
				return 0
			}
			return 55 + x*40
		}
		return fmt.Sprintf("#%02x%02x%02x", f(n/36), f(n%36/6), f(n%6))
	}
	v := (8 + (i-232)*10)
	if v > 255 {
		v = 255
	}
	return fmt.Sprintf("#%02x%02x%02x", v, v, v)
}
func resolveThemeValue(v any, vars map[string]any, seen map[string]bool) (string, error) {
	switch x := v.(type) {
	case float64:
		if x < 0 || x >= math.Exp2(64) || x != math.Trunc(x) {
			return "", fmt.Errorf("Invalid color value: %v", x)
		}
		return ansi256ThemeColor(uint64(x)), nil
	case string:
		if x == "" {
			return "#e5e5e7", nil
		}
		if strings.HasPrefix(x, "#") {
			return x, nil
		}
		if seen[x] {
			return "", fmt.Errorf("Circular variable reference detected: %s", x)
		}
		next, ok := vars[x]
		if !ok {
			return "", fmt.Errorf("Variable reference not found: %s", x)
		}
		seen[x] = true
		return resolveThemeValue(next, vars, seen)
	default:
		return "", fmt.Errorf("Invalid color value: %v", x)
	}
}

// ResolveExportTheme resolves the JSON theme palette into export CSS variables.
func ResolveExportTheme(raw string) (ExportTheme, error) {
	var root map[string]any
	if e := json.Unmarshal([]byte(raw), &root); e != nil {
		return ExportTheme{}, e
	}
	vars, ok := root["vars"].(map[string]any)
	if !ok {
		return ExportTheme{}, fmt.Errorf("missing vars")
	}
	colors, ok := root["colors"].(map[string]any)
	if !ok {
		return ExportTheme{}, fmt.Errorf("missing colors")
	}
	export, ok := root["export"].(map[string]any)
	if !ok {
		return ExportTheme{}, fmt.Errorf("missing export")
	}
	get := func(k string) (string, error) {
		v, ok := export[k]
		if !ok {
			return "", fmt.Errorf("missing export %q", k)
		}
		return resolveThemeValue(v, vars, map[string]bool{})
	}
	body, e := get("pageBg")
	if e != nil {
		return ExportTheme{}, e
	}
	container, e := get("cardBg")
	if e != nil {
		return ExportTheme{}, e
	}
	info, e := get("infoBg")
	if e != nil {
		return ExportTheme{}, e
	}
	if _, ok := colors["refinementHeader"]; !ok {
		colors["refinementHeader"] = "#9575cd"
	}
	if _, ok := colors["refinementSummary"]; !ok {
		colors["refinementSummary"] = "#b7a1d6"
	}
	keys := make([]string, 0, len(colors))
	for k := range colors {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := []string{}
	for _, k := range keys {
		c, e := resolveThemeValue(colors[k], vars, map[string]bool{})
		if e != nil {
			return ExportTheme{}, e
		}
		lines = append(lines, fmt.Sprintf("--%s: %s;", k, c))
	}
	lines = append(lines, "--exportPageBg: "+body+";", "--exportCardBg: "+container+";", "--exportInfoBg: "+info+";")
	return ExportTheme{strings.Join(lines, "\n      "), body, container, info}, nil
}
