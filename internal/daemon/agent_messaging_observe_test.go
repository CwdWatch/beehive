package daemon

import (
	"github.com/csmoke66/beehive/internal/core"
	"strings"
	"testing"
)

func TestObserveRosterProjectsFamilyAndDescendantState(t *testing.T) {
	identity := FamilyIdentity{ActiveSessionID: "self", SessionID: "self-id", SessionFile: "/sessions/self.jsonl"}
	rows := []any{map[string]any{"activeSessionId": "self", "sessionId": "self-id", "isSessionActive": true, "isStreaming": true, "isRunningTools": true, "firstMessage": "hello"}, map[string]any{"activeSessionId": "child", "sessionId": "child-id", "parentSessionId": "self-id", "isStreaming": true}, map[string]any{"activeSessionId": "grandchild", "sessionId": "grandchild-id", "parentSessionId": "child-id", "runtimeKind": "subagent"}, map[string]any{"activeSessionId": "outside", "sessionId": "outside-id", "runtimeKind": "subagent"}}
	depths := descendantDepths(rows, identity)
	summaries := summariesFromRoster(rows, identity, nil, depths)
	if len(summaries) != 3 {
		t.Fatalf("summaries=%#v", summaries)
	}
	if summaries[0].Status != core.AgentFamilyRunning || summaries[0].Activity == nil || *summaries[0].Activity != core.AgentObserveTool {
		t.Fatalf("current activity/status: %#v", summaries[0])
	}
	if summaries[1].Relationship == nil || *summaries[1].Relationship != core.AgentFamilyChild || summaries[2].Depth == nil || *summaries[2].Depth != 2 {
		t.Fatalf("family/depth rows: %#v", summaries)
	}
}
func TestDescendantDepthsIgnoresMissingParentEdges(t *testing.T) {
	identity := FamilyIdentity{ActiveSessionID: "self", SessionID: "self-id"}
	rows := []any{
		map[string]any{"activeSessionId": "child", "parentSessionId": "self-id"},
		map[string]any{"activeSessionId": "grandchild", "parentActiveSessionId": "child"},
		map[string]any{"activeSessionId": "unrelated"},
	}
	depths := descendantDepths(rows, identity)
	if len(depths) != 2 || depths["child"] != 1 || depths["grandchild"] != 2 {
		t.Fatalf("unexpected descendants: %#v", depths)
	}
}

func TestObserveParentRelationshipAlias(t *testing.T) {
	parent := core.AgentFamilyParent
	rows := []core.AgentObserveSummary{{SessionID: "parent-id", Relationship: &parent}}
	got, err := findObserveTarget(rows, "parent")
	if err != nil || got == nil || got.SessionID != "parent-id" {
		t.Fatalf("parent alias = %#v, %v", got, err)
	}
}

func TestObserveMessagePreviewAndTargetAmbiguity(t *testing.T) {
	full := MessagePreviewText(map[string]any{"content": []any{map[string]any{"text": "ab"}, map[string]any{"text": "cd"}}})
	if full != "abcd" || TruncateChars(full, 3) != "abc" {
		t.Fatalf("preview %q", full)
	}
	name := "same"
	rows := []core.AgentObserveSummary{{SessionID: "a-one", SessionName: &name}, {SessionID: "b-one", SessionName: &name}}
	if _, err := findObserveTarget(rows, "same"); err == nil || !strings.Contains(err.Error(), "Ambiguous active session") {
		t.Fatalf("expected ambiguity, got %v", err)
	}
}
func TestParseContextHealthRejectsMalformedOptionalFields(t *testing.T) {
	_, err := parseContextHealth(map[string]any{"activeSessionId": "s", "isStreaming": false, "isCompacting": false, "sessionId": nil, "sessionName": nil, "parentActiveSessionId": nil, "toolOutputTokens": nil, "contextWindow": nil, "toolOutputPercent": -1.0, "lastReleaseKind": nil, "toolResultsSinceRelease": nil, "activeSecondsSinceCompaction": nil, "compactionEpoch": nil, "relationship": nil}, 0)
	if err == nil {
		t.Fatal("negative context percentage accepted")
	}
}

func TestPassiveObserveSummaryHasNoActiveSessionID(t *testing.T) {
	id := FamilyIdentity{ActiveSessionID: "parent-active", SessionID: "parent"}
	rows := []any{map[string]any{"id": "child-session", "sessionId": "child-session", "parentSessionId": "parent"}}
	summaries := summariesFromRoster(rows, id, nil, nil)
	if len(summaries) != 1 || summaries[0].Status != core.AgentFamilyInactive || summaries[0].ActiveSessionID != nil {
		t.Fatalf("passive session advertised as active: %#v", summaries)
	}
}

func TestObserveTargetMatchesHistoricalSessionAlias(t *testing.T) {
	identity := FamilyIdentity{ActiveSessionID: "self", SessionID: "self-session"}
	rows := []any{map[string]any{"id": "child-session", "sessionId": "child-session", "parentSessionId": "self-session", "aliases": []any{"old-active"}}}
	summaries := summariesFromRoster(rows, identity, nil, nil)
	target, err := findObserveTarget(summaries, "old-active")
	if err != nil || target == nil || target.SessionID != "child-session" {
		t.Fatalf("historical selector not resolved: %#v, %v", target, err)
	}
}
