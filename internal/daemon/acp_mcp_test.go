package daemon

import (
	"strings"
	"testing"
)

func TestResolveAcpMcpServersValidatesUnionAndDuplicates(t *testing.T) {
	valid := map[string]any{"name": "demo", "type": "stdio", "command": "cat", "args": []any{"-u"}, "env": []any{map[string]any{"name": "A", "value": "1"}}}
	got, err := ResolveAcpMcpServers([]any{map[string]any{"ignored": true}, valid}, "/tmp/session")
	if err != nil || len(got) != 1 || got[0].Cwd != "/tmp/session" || got[0].Env["A"] != "1" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = ResolveAcpMcpServers([]any{valid, valid}, "/"); err == nil {
		t.Fatal("duplicate admitted")
	}
}
func TestAcpMCPNameLengthAndHeaderValuesMatchNodeValidation(t *testing.T) {
	if !AcpMCPServerNameMatches("a"+strings.Repeat("b", 63), 64) || AcpMCPServerNameMatches("a"+strings.Repeat("b", 64), 64) {
		t.Fatal("server name limit must be 64 ASCII characters")
	}
	if AcpMCPServerNameMatches("a"+strings.Repeat("é", 63), 64) {
		t.Fatal("non-ASCII server name accepted")
	}
	for _, value := range []string{"ok\tvalue", "café"} {
		if !AcpMCPValidHeaderValue(value) {
			t.Fatalf("valid header value rejected: %q", value)
		}
	}
	for _, value := range []string{"bad\x00", "bad\rvalue", "bad\nvalue", "bad\x7f"} {
		if AcpMCPValidHeaderValue(value) {
			t.Fatalf("invalid header value accepted: %q", value)
		}
	}
}

func TestResolveAcpMcpServersPreservesHTTPURL(t *testing.T) {
	server := map[string]any{"name": "demo", "type": "http", "url": "HTTPS://example.test/café", "headers": []any{}}
	got, err := ResolveAcpMcpServers([]any{server}, "/")
	if err != nil || len(got) != 1 || got[0].URL != "https://example.test/café" {
		t.Fatalf("got %+v, error %v", got, err)
	}
}

func TestResolveAcpMcpServersRejectsHTTPCredentialsAndBadHeaders(t *testing.T) {
	server := map[string]any{"name": "h", "type": "http", "url": "https://user:secret@example.test/mcp", "headers": []any{}}
	if _, err := ResolveAcpMcpServers([]any{server}, "/"); err == nil {
		t.Fatal("credentials accepted")
	}
	server["url"] = "https://example.test/mcp"
	server["headers"] = []any{map[string]any{"name": "X\nBad", "value": "v"}}
	if _, err := ResolveAcpMcpServers([]any{server}, "/"); err == nil {
		t.Fatal("bad header accepted")
	}
}
