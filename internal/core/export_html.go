package core

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const ExportAppName = "beehive"

type SessionExportData struct {
	Header        any     `json:"header"`
	Entries       []any   `json:"entries"`
	LeafID        *string `json:"leafId"`
	SystemPrompt  *string `json:"systemPrompt,omitempty"`
	Tools         []any   `json:"tools,omitempty"`
	RenderedTools any     `json:"renderedTools,omitempty"`
}

func DefaultHTMLOutputPath(sessionFile string) string {
	name := filepath.Base(sessionFile)
	name = strings.TrimSuffix(name, ".jsonl")
	return "beehive-session-" + name + ".html"
}

// GenerateExportHTML fills the export template and embeds base64-encoded session JSON.
func GenerateExportHTML(data SessionExportData, theme ExportTheme, templateHTML, templateCSS, templateJS, markedJS, highlightJS string) string {
	raw, _ := json.Marshal(data)
	css := strings.Replace(templateCSS, "{{THEME_VARS}}", theme.ThemeVars, 1)
	css = strings.Replace(css, "{{BODY_BG}}", theme.BodyBg, 1)
	css = strings.Replace(css, "{{CONTAINER_BG}}", theme.ContainerBg, 1)
	css = strings.Replace(css, "{{INFO_BG}}", theme.InfoBg, 1)
	html := strings.Replace(templateHTML, "{{CSS}}", css, 1)
	html = strings.Replace(html, "{{JS}}", templateJS, 1)
	html = strings.Replace(html, "{{SESSION_DATA}}", base64.StdEncoding.EncodeToString(raw), 1)
	html = strings.Replace(html, "{{MARKED_JS}}", markedJS, 1)
	return strings.Replace(html, "{{HIGHLIGHT_JS}}", highlightJS, 1)
}

// WriteSessionExport writes HTML to the requested output or its default name.
func WriteSessionExport(html, sessionFile string, output *string) (string, error) {
	name := DefaultHTMLOutputPath(sessionFile)
	if output != nil {
		name = *output
	}
	if e := os.WriteFile(name, []byte(html), 0644); e != nil {
		return "", fmt.Errorf("write export: %w", e)
	}
	return name, nil
}
