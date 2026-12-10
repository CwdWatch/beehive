package daemon

import (
	"context"

	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReplayDeleteUsageDropsInvalidModelBreakdown(t *testing.T) {
	const spawn = `{"v":1,"op":"spawn","at":"now","childId":"c","parent":"p.jsonl","child":"c.jsonl","depth":1,"name":"child"}`
	const deletion = `{"v":1,"op":"delete","at":"now","childId":"c","child":"c.jsonl","reason":"user","usage":{"inputTokens":4,"outputTokens":5,"cost":1,"byModel":`
	for _, breakdown := range []string{
		`[null]`,
		`[{"provider":"faux","id":"one","input":4,"output":5,"cacheRead":0,"cacheWrite":0}]`,
		`[{"provider":"faux","id":"one","input":4,"output":5,"cacheRead":0,"cacheWrite":null,"cost":1}]`,
		`[{"Provider":"faux","id":"one","input":4,"output":5,"cacheRead":0,"cacheWrite":0,"cost":1}]`,
	} {
		edges, errs := ReplayLedger([]byte(spawn + "\n" + deletion + breakdown + "}}"))
		want := &SessionUsageSummary{InputTokens: 4, OutputTokens: 5, Cost: 1}
		if len(errs) != 0 || len(edges) != 1 || !edges[0].Deleted || !reflect.DeepEqual(edges[0].Usage, want) || edges[0].ByModel != nil {
			t.Errorf("breakdown %s: replay = %+v, errors = %v; want deleted edge with valid totals and unknown breakdown", breakdown, edges, errs)
		}
	}
}

func TestReplayDeleteUsageRequiresFlatTotalsAndCompleteBreakdown(t *testing.T) {
	const spawn = `{"v":1,"op":"spawn","at":"now","childId":"c","parent":"p.jsonl","child":"c.jsonl","depth":1,"name":"child"}`
	const deletion = `{"v":1,"op":"delete","at":"now","childId":"c","child":"c.jsonl","reason":"user","usage":`
	for _, usage := range []string{
		`{"summary":{"inputTokens":4,"outputTokens":5,"cost":1}}`,
		`{"inputTokens":4,"outputTokens":5,"cost":1,"costBreakdown":null}`,
		`{"inputTokens":4,"outputTokens":5,"cost":1,"costBreakdown":{"total":1}}`,
	} {
		edges, errs := ReplayLedger([]byte(spawn + "\n" + deletion + usage + "}"))
		if len(edges) != 1 || edges[0].Deleted || len(errs) != 1 || !strings.Contains(errs[0].Error(), "line 2: invalid delete usage") {
			t.Errorf("usage %s: replay = %+v, errors = %v; want live edge and indexed error", usage, edges, errs)
		}
	}
	const flat = `{"summary":{},"inputTokens":4,"outputTokens":5,"cost":1,"costBreakdown":{"input":1,"output":0,"cacheRead":0,"cacheWrite":0,"total":1}}`
	edges, errs := ReplayLedger([]byte(spawn + "\n" + deletion + flat + "}"))
	want := &SessionUsageSummary{InputTokens: 4, OutputTokens: 5, Cost: 1, CostBreakdown: &UsageCost{Input: 1, Total: 1}}
	if len(errs) != 0 || len(edges) != 1 || !edges[0].Deleted || !reflect.DeepEqual(edges[0].Usage, want) {
		t.Fatalf("valid flat usage: replay = %+v, errors = %v; want deleted edge with %+v", edges, errs, want)
	}
}

func TestAppendDeleteUsageModelWireBytes(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	cases := []struct {
		models []ModelUsageSummary
		want   string
	}{
		{nil, `{"inputTokens":4,"outputTokens":5,"cost":1.0}`},
		{[]ModelUsageSummary{}, `{"inputTokens":4,"outputTokens":5,"cost":1.0,"byModel":[]}`},
		{[]ModelUsageSummary{{Provider: "faux", ID: "one", Input: 4, Output: 5, Cost: 1}}, `{"inputTokens":4,"outputTokens":5,"cost":1.0,"byModel":[{"provider":"faux","id":"one","input":4,"output":5,"cacheRead":0,"cacheWrite":0,"cost":1.0}]}`},
	}
	for _, tc := range cases {
		if err := ledger.AppendDeleteWithUsage("child", filepath.Join(dir, "child.jsonl"), RlmLedgerDeleteUser, &SessionUsageSummary{InputTokens: 4, OutputTokens: 5, Cost: 1}, tc.models); err != nil {
			t.Fatal(err)
		}
		database, err := db.OpenHome(ledger.agentDir)
		if err != nil {
			t.Fatal(err)
		}
		var line string
		if err := database.QueryRow(`SELECT payload FROM rlm_ledger_events WHERE ledger_key = ? ORDER BY id DESC LIMIT 1`, filepath.Base(ledger.path)).Scan(&line); err != nil {
			t.Fatal(err)
		}
		var record struct {
			Usage json.RawMessage `json:"usage"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if string(record.Usage) != tc.want {
			t.Errorf("usage = %s, want %s", record.Usage, tc.want)
		}
	}
}

func TestDeletedChildKnownEmptyModelUsageSurvivesCache(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	parent, child := filepath.Join(dir, "parent.jsonl"), filepath.Join(dir, "child.jsonl")
	if err := ledger.Append(map[string]any{"op": "spawn", "at": "now", "childId": "child", "child": child, "parent": parent, "depth": 1, "name": "child"}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendDeleteWithUsage("child", child, RlmLedgerDeleteUser, &SessionUsageSummary{Cost: 0.5}, []ModelUsageSummary{}); err != nil {
		t.Fatal(err)
	}
	for read := range 2 {
		edges, deleted, err := ledger.EdgesWithDeletedChildren()
		if err != nil || len(edges) != 1 {
			t.Fatalf("read %d: edges = %v (%v)", read, edges, err)
		}
		if edges[0].DeletedUsageByModel == nil {
			t.Errorf("read %d: empty model breakdown became unknown", read)
		}
		nodes := (ContextLedger{Deleted: map[string][]DeletedChildUsage{core.SessionIDFromRef(parent): deleted[CanonicalSessionPath(parent)]}}).DeletedNodes(parent)
		if len(nodes) != 1 {
			t.Fatalf("read %d: nodes = %v, want one", read, nodes)
		}
		models, err := json.Marshal(nodes[0].(map[string]any)["ownUsageByModel"])
		if err != nil || string(models) != "[]" {
			t.Errorf("read %d: model breakdown = %s (%v), want []", read, models, err)
		}
	}
}

func TestDeletedChildUsageAmendmentReplaysExactReplacement(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	child := filepath.Join(dir, "child.jsonl")
	if err := ledger.Append(map[string]any{"op": "spawn", "at": "now", "childId": "child", "child": child, "parent": filepath.Join(dir, "parent.jsonl"), "depth": 1, "name": "child"}); err != nil {
		t.Fatal(err)
	}
	const tokens = 9007199254740993
	for _, tc := range []struct {
		input  uint64
		models []ModelUsageSummary
	}{
		{tokens, []ModelUsageSummary{{Provider: "faux", ID: "one", Input: tokens}}},
		{tokens + 2, nil},
		{0, []ModelUsageSummary{}},
	} {
		want := SessionUsageSummary{InputTokens: tc.input}
		if err := ledger.AppendDeleteWithUsage("child", child, RlmLedgerDeleteUser, &want, tc.models); err != nil {
			t.Fatal(err)
		}
		edges, _, err := ledger.Read()
		if err != nil || len(edges) != 1 {
			t.Fatalf("replay = %v (%v), want one edge", edges, err)
		}
		if got := edges[0].Usage; !reflect.DeepEqual(got, &want) {
			t.Errorf("usage = %+v, want %+v", got, &want)
		}
		if got := edges[0].ByModel; !reflect.DeepEqual(got, tc.models) {
			t.Errorf("model usage = %#v, want %#v", got, tc.models)
		}
	}
}

func TestDeletedChildUsageAmendmentSurvivesTranscriptRemoval(t *testing.T) {
	dir := t.TempDir()
	ledger := NewRLMChildLedger(filepath.Join(dir, "agent"), dir)
	child := filepath.Join(dir, "child.jsonl")
	const transcript = `{"type":"session","version":3,"id":"child","cwd":"/","timestamp":"t"}
{"type":"custom","id":"usage","parentId":null,"timestamp":"t","customType":"model_usage","data":{"provider":"faux","modelId":"one","usage":{"input":3,"output":4,"totalTokens":7,"cost":{"total":0.5}}}}
`
	parts := strings.SplitN(strings.TrimSpace(transcript), "\n", 2)
	seedTranscript(t, filepath.Join(dir, "agent"), "child", parts[0], parts[1])
	if err := ledger.Append(map[string]any{"op": "spawn", "at": "now", "childId": "child", "child": child, "parent": filepath.Join(dir, "parent.jsonl"), "depth": 1, "name": "child"}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendDelete("child", child, RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	if captured := appendDeletedChildUsageAmendments(ledger, child, "child"); captured == nil || *captured != 1 {
		t.Fatalf("expected one usage amendment, got %v", captured)
	}
	transcripts, err := core.TranscriptsForHome(filepath.Join(dir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Delete(context.Background(), "child"); err != nil {
		t.Fatal(err)
	}
	edges, _, err := ledger.Read()
	if err != nil || len(edges) != 1 {
		t.Fatalf("replay = %v (%v), want one edge", edges, err)
	}
	want := []ModelUsageSummary{{Provider: "faux", ID: "one", Input: 3, Output: 4, Cost: 0.5}}
	if !reflect.DeepEqual(edges[0].ByModel, want) {
		t.Fatalf("amended model usage = %+v, want %+v", edges[0].ByModel, want)
	}
}

func TestDeletedDescendantUsageFoldsTombstonesAndSkipsDuplicateOrLivePaths(t *testing.T) {
	base := t.TempDir()
	agentDir := filepath.Join(base, "agent")
	sessionsDir := filepath.Join(base, "sessions")
	artifactDir := filepath.Join(agentDir, RlmSessionArtifactsDir, "partition", "nested")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(artifactDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	root := filepath.Join(sessionsDir, "root.jsonl")
	middle := filepath.Join(artifactDir, "middle.jsonl")
	leaf := filepath.Join(artifactDir, "leaf.jsonl")
	duplicate := filepath.Join(artifactDir, "duplicate.jsonl")
	live := filepath.Join(artifactDir, "live.jsonl")
	t.Setenv(AgentDirEnv, agentDir)
	seedTranscript(t, agentDir, "leaf", `{"type":"session","id":"leaf","timestamp":"t","cwd":"/"}`, `{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","usage":{"input":3,"output":4,"cacheRead":0,"cacheWrite":0,"totalTokens":7,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}`)

	appendDeleted := func(id, parent, child string, usage *SessionUsageSummary) {
		t.Helper()
		if err := ledger.Append(map[string]any{"op": "spawn", "at": "now", "childId": id, "parent": parent, "child": child, "depth": 1, "name": id}); err != nil {
			t.Fatal(err)
		}
		if err := ledger.AppendDeleteWithUsage(id, child, "user", usage, nil); err != nil {
			t.Fatal(err)
		}
	}
	appendDeleted("middle", root, middle, &SessionUsageSummary{InputTokens: 2, OutputTokens: 1, Cost: 1})
	appendDeleted("leaf", middle, leaf, nil)
	appendDeleted("duplicate-first", root, duplicate, &SessionUsageSummary{InputTokens: 5})
	appendDeleted("duplicate-second", filepath.Join(sessionsDir, "other.jsonl"), duplicate, &SessionUsageSummary{InputTokens: 99})
	appendDeleted("also-live", root, live, &SessionUsageSummary{InputTokens: 11})
	if err := ledger.Append(map[string]any{"op": "spawn", "at": "now", "childId": "live-edge", "parent": root, "child": live, "depth": 1, "name": "live"}); err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(sessionsDir, "catalog-child.jsonl")
	seedTranscript(t, agentDir, "catalog-child", `{"type":"session","id":"catalog-child","timestamp":"t","cwd":"/"}`, "")
	appendDeleted("catalog", root, catalog, &SessionUsageSummary{InputTokens: 13})

	bucket, err := ledger.DeletedDescendantUsageByParent()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bucket[CanonicalSessionPath(root)], (SessionUsageSummary{InputTokens: 10, OutputTokens: 5, Cost: 1}); got.InputTokens != want.InputTokens || got.OutputTokens != want.OutputTokens || got.Cost != want.Cost {
		t.Fatalf("root bucket=%+v, want %+v", got, want)
	}
	if got, want := bucket[CanonicalSessionPath(middle)], (SessionUsageSummary{InputTokens: 3, OutputTokens: 4}); got.InputTokens != want.InputTokens || got.OutputTokens != want.OutputTokens {
		t.Fatalf("middle bucket=%+v, want %+v", got, want)
	}
	if _, ok := bucket[CanonicalSessionPath(filepath.Join(sessionsDir, "other.jsonl"))]; ok {
		t.Fatal("duplicate child billed to a second parent")
	}
}
