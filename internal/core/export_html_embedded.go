package core

import (
	"embed"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
)

//go:embed export_html_assets/template.html export_html_assets/template.css export_html_assets/template.js export_html_assets/vendor/marked.min.js export_html_assets/vendor/highlight.min.js export_html_assets/NOTICE.md
var exportHTMLAssets embed.FS

// ExportSessionToHTML writes a standalone viewer using the bundled viewer assets and Beehive theme.
func ExportSessionToHTML(data SessionExportData, sessionFile string, outputPath *string) (string, error) {
	theme, err := ResolveExportTheme(types.BeehiveThemeJSON)
	if err != nil {
		return "", err
	}
	assets := make([]string, 5)
	for i, name := range []string{"template.html", "template.css", "template.js", "vendor/marked.min.js", "vendor/highlight.min.js"} {
		content, err := exportHTMLAssets.ReadFile("export_html_assets/" + name)
		if err != nil {
			return "", fmt.Errorf("read bundled export asset %s: %w", name, err)
		}
		assets[i] = string(content)
	}
	html := GenerateExportHtml(data, theme, assets[0], assets[1], assets[2], assets[3], assets[4])
	return WriteSessionExport(html, sessionFile, outputPath)
}
