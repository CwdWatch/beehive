package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultPluginInterpreterRunsAutoCompaction(t *testing.T) {
	venv := os.Getenv("BEEHIVE_KERNEL_VENV")
	if venv == "" {
		t.Skip("requires a kernel venv with beehive_plugin installed")
	}
	t.Setenv("BEEHIVE_PLUGIN_PYTHON", "")
	t.Setenv("BEEHIVE_KERNEL_PYTHON", "")
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	plugins := filepath.Join(dir, "plugins")
	if err := os.Mkdir(plugins, 0700); err != nil {
		t.Fatal(err)
	}
	code := `from beehive_plugin import on_auto_compaction, Compact
@on_auto_compaction
def compact(ctx):
    return Compact() if ctx.context_tokens > 100 else None
`
	if err := os.WriteFile(filepath.Join(plugins, "compact.py"), []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	host := NewPluginHost(nil)
	defer host.Close()
	session := NewSessionPlugins(host, RouteSession{})
	facts := map[string]any{"context_tokens": 200, "context_window": 1000, "max_output_tokens": 100, "reserve_tokens": 10, "keep_recent_tokens": 10}
	if got := session.Run("auto_compaction", ModelFacts{ContextWindow: 1000}, facts); len(got) != 1 {
		t.Fatalf("hook results = %v, want compaction", got)
	}
}

func TestPluginRouterUsageCallback(t *testing.T) {
	python := os.Getenv("BEEHIVE_KERNEL_PYTHON")
	if python == "" {
		t.Skip("requires a kernel Python with beehive_plugin installed")
	}
	dir := t.TempDir()
	code := `from beehive_plugin import router_model
@router_model(id="router", name="Router", context_window=1000, max_tokens=100)
def route(ctx):
    usage = ctx.usage("anthropic")
    return "fixture/target" if usage is None else "fixture/other"
`
	if err := os.WriteFile(filepath.Join(dir, "router.py"), []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	host := NewPluginHostWithPython(python, []string{dir}, nil)
	defer host.Close()
	got, err := host.Route(context.Background(), RouteRequest{Model: "router", Available: []string{"fixture/target"}}, NewPlanUsageSource(dir))
	if err != nil || got != "fixture/target" {
		t.Fatalf("route = %q, %v", got, err)
	}
}
