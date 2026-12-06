package cli

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestInteractiveWebOptionsKeepExplicitLaunchTarget(t *testing.T) {
	cwd, socket := t.TempDir(), "isolated.sock"
	args := interactiveWebOptions(RunOptions{Config: RuntimeConfig{Cwd: cwd}, DaemonSocket: &socket})
	if !args.open || !args.host.IsLoopback() || args.daemonSocket == nil || *args.daemonSocket != socket || args.cwd == nil || *args.cwd != cwd || args.port == nil || *args.port != 0 {
		t.Fatalf("interactive explicit launch options: %+v", args)
	}
	args = interactiveWebOptions(RunOptions{Config: RuntimeConfig{Cwd: cwd}})
	if args.port != nil {
		t.Fatal("an implicit launch should keep the configured web port")
	}
}

func TestResolveWebCommandPortUsesConfiguredDaemonPort(t *testing.T) {
	agentDir := t.TempDir()
	settings := filepath.Join(agentDir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"webServer":{"port":17991}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveWebCommandPort(webCommandArgs{}, t.TempDir(), agentDir); got != 17991 {
		t.Fatalf("configured web port = %d, want 17991", got)
	}
	explicitPort := uint16(19001)
	if got := resolveWebCommandPort(webCommandArgs{port: &explicitPort}, t.TempDir(), agentDir); got != explicitPort {
		t.Fatalf("explicit web port = %d, want %d", got, explicitPort)
	}
}

func TestWebTokenPersistsUUIDv4(t *testing.T) {
	dir := t.TempDir()
	token, err := webToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 16 || decoded[6]>>4 != 4 || decoded[8]>>6 != 2 {
		t.Fatalf("token %q is not a simple UUID v4", token)
	}
	again, err := webToken(dir)
	if err != nil || again != token {
		t.Fatalf("persisted token = %q, %v; want %q", again, err, token)
	}
}

func TestWebCommandMalformedOptions(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--port", "bad"}, "--port expects a number: invalid digit found in string"},
		{[]string{"--port", ""}, "--port expects a number: cannot parse integer from empty string"},
		{[]string{"--port", "65536"}, "--port expects a number: number too large to fit in target type"},
		{[]string{"--host", "bad"}, "--host expects an IP address: invalid IP address syntax"},
	}
	for _, tc := range cases {
		_, err := parseWebCommandArgs(tc.args)
		if err == nil || err.Error() != tc.want {
			t.Errorf("parseWebCommandArgs(%q) = %v, want %q", tc.args, err, tc.want)
		}
	}
}
