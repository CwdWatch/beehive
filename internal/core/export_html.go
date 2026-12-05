package core

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const ExportAppName = "beehive"

type SessionExportData struct {
	Header        json.RawMessage   `json:"header"`
	Entries       []json.RawMessage `json:"entries"`
	LeafID        *string           `json:"leafId"`
	SystemPrompt  *string           `json:"systemPrompt,omitempty"`
	Tools         []json.RawMessage `json:"tools,omitzero"`
	RenderedTools any               `json:"renderedTools,omitempty"`
}

func DefaultHtmlOutputPath(sessionFile string) string {
	name := filepath.Base(sessionFile)
	name = strings.TrimSuffix(name, ".jsonl")
	return "beehive-session-" + name + ".html"
}

// GenerateExportHtml fills the export template and embeds base64-encoded session JSON.
func GenerateExportHtml(data SessionExportData, theme ExportTheme, templateHTML, templateCSS, templateJS, markedJS, highlightJS string) string {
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
	name := DefaultHtmlOutputPath(sessionFile)
	if output != nil {
		name = *output
	}
	if e := os.WriteFile(name, []byte(html), 0644); e != nil {
		return "", fmt.Errorf("write export: %w", e)
	}
	return name, nil
}

// SessionDataFromFile reads the header and ordered entries from session JSONL.
func SessionDataFromFile(path string) (SessionExportData, error) {
	file, err := os.Open(path)
	if err != nil {
		return SessionExportData{}, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	var lines []json.RawMessage
	for {
		var row json.RawMessage
		err := decoder.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil {
			return SessionExportData{}, fmt.Errorf("decode session JSONL: %w", err)
		}
		if len(strings.TrimSpace(string(row))) != 0 {
			lines = append(lines, row)
		}
	}
	if len(lines) == 0 {
		return SessionExportData{}, fmt.Errorf("session file has no header")
	}
	header := append(json.RawMessage(nil), lines[0]...)
	entries := make([]json.RawMessage, 0, len(lines)-1)
	var leaf *string
	for _, raw := range lines[1:] {
		var entry struct {
			ID *string `json:"id"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil {
			return SessionExportData{}, err
		}
		entries = append(entries, append(json.RawMessage(nil), raw...))
		if entry.ID != nil {
			value := *entry.ID
			leaf = &value
		}
	}
	return SessionExportData{Header: header, Entries: entries, LeafID: leaf}, nil
}

// ExportFromFile renders a JSONL session using caller-supplied bundled assets.
func ExportFromFile(inputPath string, outputPath *string, assetsDir, themeJSON string) (string, error) {
	if _, err := os.Stat(inputPath); err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("File not found: %s", inputPath)
		}
		return "", err
	}
	data, err := SessionDataFromFile(inputPath)
	if err != nil {
		return "", err
	}
	theme, err := ResolveExportTheme(themeJSON)
	if err != nil {
		return "", err
	}
	read := func(name string) (string, error) {
		bytes, err := os.ReadFile(filepath.Join(assetsDir, name))
		return string(bytes), err
	}
	parts := make([]string, 5)
	for i, name := range []string{"template.html", "template.css", "template.js", "vendor/marked.min.js", "vendor/highlight.min.js"} {
		parts[i], err = read(name)
		if err != nil {
			return "", err
		}
	}
	rendered := GenerateExportHtml(data, theme, parts[0], parts[1], parts[2], parts[3], parts[4])
	return WriteSessionExport(rendered, inputPath, outputPath)
}

// ExportToolInfo is the model-facing tool contract included in an export.
type ExportToolInfo struct {
	Name, Description string
	Parameters        any
}

// ToolsSection converts registered tools into the export wire shape.
func ToolsSection(tools []ExportToolInfo) []json.RawMessage {
	out := make([]json.RawMessage, len(tools))
	for i, tool := range tools {
		out[i], _ = json.Marshal(struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Parameters  any    `json:"parameters"`
		}{tool.Name, tool.Description, tool.Parameters})
	}
	return out
}
