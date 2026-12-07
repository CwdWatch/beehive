package core

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

type routeTestWriter struct{ io.Writer }

func (routeTestWriter) Close() error { return nil }

func TestResolvePluginRouteClampsThinkingToTarget(t *testing.T) {
	host := &PluginHost{cmd: &exec.Cmd{}, stdin: routeTestWriter{io.Discard}, lines: bufio.NewReader(strings.NewReader(`{"result":{"model":"fixture/target"}}` + "\n"))}
	router := &types.Model{ID: "router", ContextWindow: 100, MaxTokens: 10}
	target := &types.Model{ID: "target", Provider: "fixture", ContextWindow: 200, MaxTokens: 20}
	got, err := ResolvePluginRoute(context.Background(), host, nil, router, []*types.Model{target}, RouteTurnFacts{ThinkingLevel: types.ThinkingLevelHigh})
	if err != nil {
		t.Fatal(err)
	}
	if got.ThinkingLevel != types.ThinkingLevelOff {
		t.Fatalf("thinking level = %q, want off for non-reasoning target", got.ThinkingLevel)
	}
}
