package cli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func captureFactoryOutput(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := fn()
	_ = w.Close()
	os.Stdout = old
	var b bytes.Buffer
	_, _ = b.ReadFrom(r)
	_ = r.Close()
	return code, b.String()
}

func TestFactoryListRendering(t *testing.T) {
	code, out := captureFactoryOutput(t, func() int {
		return renderFactoryList(map[string]any{"ok": true, "machines": []any{map[string]any{"name": "abc", "source": "repo", "description": "desc"}}}, false)
	})
	if code != 0 || out != "abc  repo  desc\n" {
		t.Fatalf("code=%d output=%q", code, out)
	}
}

func TestFactoryDispatchErrorsAndJSON(t *testing.T) {
	code, out := captureFactoryOutput(t, func() int {
		return renderFactoryResult(map[string]any{"ok": true, "name": "m", "path": "/tmp/m"}, true, "imported")
	})
	if code != 0 || out == "" || out[0] != '{' {
		t.Fatalf("code=%d output=%q", code, out)
	}
	code, _ = captureFactoryOutput(t, func() int {
		return renderFactoryList(map[string]any{"ok": false, "errors": []any{"invalid machine"}}, false)
	})
	if code != 1 {
		t.Fatalf("error dispatch code=%d", code)
	}
}

func TestFactoryCommandSuggestsUnknownSubcommands(t *testing.T) {
	oldStderr := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	os.Stderr = writer
	defer func() { os.Stderr = oldStderr }()
	code := RunFactoryCommand([]string{"lis"})
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if code != 1 || !strings.Contains(string(output), `did you mean "list"?`) {
		t.Fatalf("code=%d output=%q", code, output)
	}
}
