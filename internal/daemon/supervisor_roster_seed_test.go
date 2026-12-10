package daemon

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func seedRosterTranscript(t *testing.T, id, headerID, cwd, parent string, withUsage bool) {
	t.Helper()
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(map[string]any{"type": "session", "version": 3, "id": headerID, "timestamp": "2026-09-29T00:00:00.000Z", "cwd": cwd, "parentSession": parent, "rlmDepth": 1})
	if err != nil {
		t.Fatal(err)
	}
	rows := []string{
		`{"type":"model_change","id":"model-1","parentId":null,"timestamp":"2026-09-29T00:00:00.100Z","provider":"live","modelId":"mock-1"}`,
		`{"type":"thinking_level_change","id":"thinking-1","parentId":"model-1","timestamp":"2026-09-29T00:00:00.200Z","thinkingLevel":"low"}`,
	}
	if withUsage {
		rows = append(rows, `{"type":"message","id":"dm1a","parentId":null,"timestamp":"2026-09-29T00:00:02.100Z","message":{"role":"assistant","content":[{"type":"text","text":"work complete"}],"timestamp":2100,"usage":{"input":60,"output":6,"cacheRead":0,"cacheWrite":0,"totalTokens":66,"cost":{"input":0,"output":0.3,"cacheRead":0,"cacheWrite":0,"total":0.3}}}}`)
	}
	if err := transcripts.Replace(context.Background(), id, string(header), rows); err != nil {
		t.Fatal(err)
	}
}

func TestFamilyDescendsFromMatchesIntermediateRootAndBreaksCycles(t *testing.T) {
	parents := map[string]string{"/child": "/middle", "/middle": "/root"}
	if !FamilyDescendsFrom(parents, "/child", map[string]struct{}{filepath.Clean("/middle"): {}}) {
		t.Fatal("intermediate registered root should anchor family")
	}
	parents["/root"] = "/child"
	if FamilyDescendsFrom(parents, "/child", map[string]struct{}{filepath.Clean("/missing"): {}}) {
		t.Fatal("cycle without a root must stop")
	}
}

func TestSeededRosterSummaryIsEdgeOnlyAndHydratesDisplay(t *testing.T) {
	edge := RlmLedgerEdge{ChildID: "sub-1", Parent: "/sessions/parent.jsonl", Child: "/sessions/child.jsonl", Depth: 1, Name: "worker"}
	agentID, raw, file := SeededRosterSummary(edge)
	if agentID != "/sessions/parent.jsonl#sub-1" || file != "/sessions/child.jsonl" {
		t.Fatalf("identity/file: %q %q", agentID, file)
	}
	if !strings.HasPrefix(string(raw), `{"id":"child","lifecycle":"live","activity":"idle"`) {
		t.Fatalf("seed field order or fields changed: %s", raw)
	}
	var summary map[string]any
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatal(err)
	}
	if summary["cwd"] != "/sessions" || summary["messageCount"].(float64) != 0 {
		t.Fatalf("edge-only summary=%v", summary)
	}
}

func TestHydrateSeededRosterSummaryUsesPersistedDisplayAndUsage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	child := filepath.Join(dir, "sub-9.jsonl")
	parent := filepath.Join(dir, "root.jsonl")
	seedRosterTranscript(t, "sub-9", "persisted-header-id", "/tmp/project", parent, true)
	edge := RlmLedgerEdge{ChildID: "sub-9", Parent: parent, Child: child, Depth: 1, Name: "worker-a"}
	agentID, summary, canonicalFile := SeededRosterSummary(edge)
	if agentID != parent+"#sub-9" || canonicalFile != CanonicalSessionPath(child) {
		t.Fatalf("seed candidate identity/file = %q / %q", agentID, canonicalFile)
	}
	hydrated, ok := HydrateSeededRosterSummary(summary, child)
	if !ok {
		t.Fatal("readable transcript did not hydrate")
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(hydrated, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"sessionId":     `"sub-9"`,
		"runtimeKind":   `"subagent"`,
		"rlmChildId":    `"sub-9"`,
		"rlmDepth":      "1",
		"sessionName":   `"worker-a"`,
		"cwd":           `"/tmp/project"`,
		"thinkingLevel": `"low"`,
	} {
		if string(got[key]) != want {
			t.Errorf("hydrated %s=%s, want %s", key, got[key], want)
		}
	}
	var model map[string]string
	if err := json.Unmarshal(got["model"], &model); err != nil {
		t.Fatal(err)
	}
	if model["provider"] != "live" || model["modelId"] != "mock-1" {
		t.Fatalf("durable model = %#v", model)
	}
	var usage SessionUsageSummary
	if err := json.Unmarshal(got["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	if usage.InputTokens != 60 || usage.OutputTokens != 6 || usage.Cost != 0.3 {
		t.Fatalf("hydrated usage = %#v", usage)
	}
	_, fallback, _ := SeededRosterSummary(RlmLedgerEdge{
		ChildID: "sub-x", Parent: parent, Child: filepath.Join(dir, "gone", "sub-x.jsonl"), Depth: 2, Name: "worker-x",
	})
	if _, ok := HydrateSeededRosterSummary(fallback, filepath.Join(dir, "gone", "sub-x.jsonl")); ok {
		t.Fatal("missing transcript unexpectedly hydrated")
	}
	var fallbackFields map[string]json.RawMessage
	if err := json.Unmarshal(fallback, &fallbackFields); err != nil {
		t.Fatal(err)
	}
	if string(fallbackFields["cwd"]) != `"`+filepath.Join(dir, "gone")+`"` || fallbackFields["model"] != nil || fallbackFields["thinkingLevel"] != nil {
		t.Fatalf("edge-only fallback = %s", fallback)
	}
}

func TestSeededRosterEntryUnchangedUsesSemanticJSONEquality(t *testing.T) {
	entry := AgentRosterEntry{
		AgentID: "root#child",
		Summary: json.RawMessage(`{"sessionId":"child","cwd":"/tmp"}`),
		Rest:    map[string]json.RawMessage{"extra": json.RawMessage(`{"a":1,"b":2}`)},
	}
	reordered := entry
	reordered.Summary = json.RawMessage(`{"cwd":"/tmp","sessionId":"child"}`)
	reordered.Rest = map[string]json.RawMessage{"extra": json.RawMessage(`{"b":2,"a":1}`)}
	if !seededRosterEntryUnchanged(entry, reordered) {
		t.Fatal("object key order should not make the semantic roster entry different")
	}
	reordered.Summary = json.RawMessage(`{"cwd":"/other","sessionId":"child"}`)
	if seededRosterEntryUnchanged(entry, reordered) {
		t.Fatal("a durable summary change must invalidate the hydration snapshot")
	}
}
