package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
)

func ExportSession(input, output string) error {
	f, e := os.Open(input)
	if e != nil {
		if os.IsNotExist(e) {
			return fmt.Errorf("File not found: %s", input)
		}
		return e
	}
	defer f.Close()
	if output == "" {
		output = strings.TrimSuffix(input, filepath.Ext(input)) + ".html"
	}
	var b strings.Builder
	b.WriteString("<!doctype html><meta charset=\"utf-8\"><title>Beehive session</title><main>")
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 16*1024*1024)
	for sc.Scan() {
		var row map[string]any
		if json.Unmarshal(sc.Bytes(), &row) != nil {
			continue
		}
		if row["type"] != "message" {
			continue
		}
		raw, _ := json.Marshal(row["message"])
		b.WriteString("<pre>")
		b.WriteString(html.EscapeString(string(raw)))
		b.WriteString("</pre>")
	}
	if e = sc.Err(); e != nil {
		return e
	}
	b.WriteString("</main>")
	return os.WriteFile(output, []byte(b.String()), 0600)
}
func RunSessionExport(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "--export requires a value")
		return 1
	}
	out := ""
	if len(args) > 1 {
		out = args[1]
	}
	if e := ExportSession(args[0], out); e != nil {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	if out == "" {
		out = strings.TrimSuffix(args[0], filepath.Ext(args[0])) + ".html"
	}
	fmt.Println("Exported to:", out)
	return 0
}
