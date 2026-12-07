package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestMCPAddUsesProvidedServerName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvAgentDir, dir)
	if code := RunMCPManagementCommand([]string{"add", "example", "--url", "https://example.com"}); code != 0 {
		t.Fatalf("add returned %d", code)
	}
	data, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Servers map[string]MCPHTTPConfig `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	want := map[string]MCPHTTPConfig{"example": {Type: "http", URL: "https://example.com/"}}
	if len(settings.Servers) != 1 || settings.Servers["example"] != want["example"] {
		t.Fatalf("servers = %#v, want %#v", settings.Servers, want)
	}
}

func TestMCPAddReplacesSettingsWithPrivateFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvAgentDir, dir)
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"other":{"value":1}}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if code := RunMCPManagementCommand([]string{"add", "example", "--url", "https://example.com"}); code != 0 {
		t.Fatalf("add returned %d", code)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("settings mode = %04o, want 0600", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"other":{"value":1},"mcpServers":{"example":{"type":"http","url":"https://example.com/"}}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("settings = %s", data)
	}
}

func TestMCPAddNullServersPreservesExplicitEmptySettings(t *testing.T) {
	d := t.TempDir()
	t.Setenv(EnvAgentDir, d)
	p := filepath.Join(d, "settings.json")
	if e := os.WriteFile(p, []byte(`{"mcpServers":null,"other":{"empty":"","zero":0,"disabled":false,"list":[],"object":{}}}`), 0600); e != nil {
		t.Fatal(e)
	}
	if code := RunMCPManagementCommand([]string{"add", "sample", "--", "server", ""}); code != 0 {
		t.Fatalf("code %d", code)
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var got, want any
	if e = json.Unmarshal(b, &got); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal([]byte(`{"mcpServers":{"sample":{"type":"stdio","command":"server","args":[""]}},"other":{"empty":"","zero":0,"disabled":false,"list":[],"object":{}}}`), &want); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %s", b)
	}
}

func TestMCPListMalformedServerMatchesEmptyListing(t *testing.T) {
	cases := []string{
		`{"mcpServers":{"invalid":{"type":"http"}}}`,
		`{"mcpServers":{"valid":{"type":"http","url":"https://example.com"},"invalid":{"type":"stdio","command":"server","args":[null]}}}`,
	}
	for _, settings := range cases {
		t.Run(settings, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(EnvAgentDir, dir)
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0600); err != nil {
				t.Fatal(err)
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stdout
			os.Stdout = w
			code := RunMCPManagementCommand([]string{"list"})
			os.Stdout = old
			w.Close()
			output, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if code != 0 || string(output) != "No user-configured MCP servers.\n" {
				t.Fatalf("got (%d, %q)", code, output)
			}
		})
	}
}

func TestMCPManagementOutput(t *testing.T) {
	t.Setenv(EnvAgentDir, t.TempDir())
	cases := []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{nil, 1, "", "Error: Usage: mcp <add|list|get|remove>.\n"},
		{[]string{"add"}, 1, "", "Error: MCP server names must be 1-64 letters, numbers, underscores, or hyphens and start with a letter or number.\n"},
		{[]string{"get", "missing"}, 1, "", "Error: MCP server \"missing\" was not found.\n"},
		{[]string{"add", "example", "--force", "--url", "https://example.com"}, 0, "Added MCP server \"example\".\n", ""},
		{[]string{"add", "example", "--force", "--url", "https://example.com"}, 0, "Replaced MCP server \"example\".\n", ""},
	}
	for _, tc := range cases {
		outR, outW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		errR, errW, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		oldOut, oldErr := os.Stdout, os.Stderr
		os.Stdout, os.Stderr = outW, errW
		code := RunMCPManagementCommand(tc.args)
		os.Stdout, os.Stderr = oldOut, oldErr
		outW.Close()
		errW.Close()
		out, _ := io.ReadAll(outR)
		stderr, _ := io.ReadAll(errR)
		outR.Close()
		errR.Close()
		if code != tc.code || string(out) != tc.stdout || string(stderr) != tc.stderr {
			t.Errorf("%q: got (%d, %q, %q), want (%d, %q, %q)", tc.args, code, out, stderr, tc.code, tc.stdout, tc.stderr)
		}
	}
}

func TestMCPMutationCanonicalizesNestedSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvAgentDir, dir)
	path := filepath.Join(dir, "settings.json")
	input := `{"other":{"values":[1e0,-0,1.2300,"\u003c\u0026\u003e","\u2028"],"dup":1,"dup":2},"mcpServers":{"old":{"type":"http","url":"https://example.invalid"}}}`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "new", "--", "<server>"}, {"remove", "old"}} {
		if code := RunMCPManagementCommand(args); code != 0 {
			t.Fatalf("%v returned %d", args, code)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var settings types.OrderedObject
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		want := "{\n    \"values\": [\n      1.0,\n      -0.0,\n      1.23,\n      \"<&>\",\n      \"\u2028\"\n    ],\n    \"dup\": 2\n  }"
		if got := string(settings.Values["other"]); got != want {
			t.Fatalf("%v: other = %s, want %s", args, got, want)
		}
		if !bytes.Contains(data, []byte(`"command": "<server>"`)) {
			t.Fatalf("%v: command not serialized as serde_json: %s", args, data)
		}
	}
}

func TestMCPMutationPreservesSettingsOrder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvAgentDir, dir)
	path := filepath.Join(dir, "settings.json")
	initial := `{"z":1,"mcpServers":{"z":{"type":"http","url":"z"},"a":{"type":"http","url":"a"},"q":{"type":"http","url":"q"}},"a":{"z":1,"a":2}}`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args    []string
		servers []string
	}{
		{[]string{"add", "new", "--url", "https://example.invalid"}, []string{"z", "a", "q", "new"}},
		{[]string{"remove", "z"}, []string{"new", "a", "q"}},
	} {
		if code := RunMCPManagementCommand(tc.args); code != 0 {
			t.Fatalf("%v returned %d", tc.args, code)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var settings, servers, unrelated types.OrderedObject
		if err := json.Unmarshal(data, &settings); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(settings.Values["mcpServers"], &servers); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(settings.Values["a"], &unrelated); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(settings.Keys, []string{"z", "mcpServers", "a"}) || !reflect.DeepEqual(servers.Keys, tc.servers) || !reflect.DeepEqual(unrelated.Keys, []string{"z", "a"}) {
			t.Fatalf("%v: root %v, servers %v, unrelated %v", tc.args, settings.Keys, servers.Keys, unrelated.Keys)
		}
	}
}
