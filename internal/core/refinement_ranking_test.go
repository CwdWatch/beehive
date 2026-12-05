package core

import (
	"math"
	"strings"
	"testing"
)

func TestHarnessQueryTermsAndRelevanceRanking(t *testing.T) {
	terms := HarnessQueryTermsFromText("fix the worktree? then 修复登录问题")
	for _, want := range []string{"worktree", "then", "修复", "登录"} {
		if !containsString(terms, want) {
			t.Fatalf("query terms %v do not contain %q", terms, want)
		}
	}
	if containsString(terms, "fix") {
		t.Fatalf("short word should not be a query term: %v", terms)
	}
	duplicates := HarnessQueryTermsFromText("alpha alpha alpha")
	if len(duplicates) != 1 || duplicates[0] != "alpha" {
		t.Fatalf("duplicate query terms were not removed: %v", duplicates)
	}

	common0 := makeRankedHarnessEntry("common0", "Session notes", "session text")
	common1 := makeRankedHarnessEntry("common1", "Session notes", "session text")
	rare := makeRankedHarnessEntry("rare", "Quantum note", "quantum text")
	corpus := []HarnessEntry{common0, common1, rare}
	query := HarnessQueryTerms{"session": 1, "quantum": 1, "missing": 1}
	idf := HarnessQueryTermIDF(corpus, query)
	if len(idf) != 2 || math.Abs(idf["session"]-math.Log(2.5)) > 1e-9 || math.Abs(idf["quantum"]-math.Log(4)) > 1e-9 {
		t.Fatalf("unexpected IDF: %v", idf)
	}
	if score := ScoreHarnessEntryForQuery(rare, query, idf); math.Abs(score-1.5*math.Log(4)) > 1e-9 {
		t.Fatalf("unexpected rare-term score: %v", score)
	}
	state := EmptyHarnessState()
	for _, entry := range corpus {
		state.Entries[RefinementKindMemory][entry.ID] = entry
	}
	limit := 2
	rendered := FormatHarnessStateForPrompt(&state, HarnessStatePromptOptions{MaxEntriesPerKind: &limit, QueryTerms: query})
	if !strings.Contains(rendered, "[global:rare]") || !strings.Contains(rendered, "+1 more memory entries") {
		t.Fatalf("ranked summary omitted the rare match or overflow: %s", rendered)
	}
}

func TestFormatHarnessStateUsesGroupAndRenderContracts(t *testing.T) {
	state := EmptyHarnessState()
	state.Entries[RefinementKindFactory]["flow"] = makeRankedHarnessEntry("flow", "Workflow", "runs a workflow")
	factory := state.Entries[RefinementKindFactory]["flow"]
	factory.Kind = RefinementKindFactory
	state.Entries[RefinementKindFactory]["flow"] = factory
	state.Refinements = []HarnessRefinementEvent{{ID: "r1", Trigger: "repeat failure", Changes: []string{"create memory:note"}, Outcome: "fixed"}}
	group := "Project Team"
	includeIPython, includeRefine, includeShell := true, true, false
	rendered := FormatHarnessStateForPrompt(&state, HarnessStatePromptOptions{
		GroupName: &group, IncludeIPythonExamples: &includeIPython, IncludeRefineExamples: &includeRefine,
		IncludeShellExamples: &includeShell,
	})
	for _, want := range []string{
		`group "Project Team"`,
		"await rlm.factory.run('<id>')",
		"recent refinements: 1",
		"repeat failure: create memory:note; outcome: fixed",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("formatted digest omitted %q: %s", want, rendered)
		}
	}
	includeIPython = false
	plain := FormatHarnessStateForPrompt(&state, HarnessStatePromptOptions{IncludeIPythonExamples: &includeIPython})
	if strings.Contains(plain, "rlm.factory.run") || !strings.Contains(plain, "Call contract: continual harness entries are routing/context hints only") {
		t.Fatalf("non-IPython contract was rendered incorrectly: %s", plain)
	}
}

func TestHarnessDigestFingerprintTracksOnlyRenderedMaterial(t *testing.T) {
	state := EmptyHarnessState()
	skill := makeRankedHarnessEntry("search", "Search", "search the web")
	skill.Kind = RefinementKindSkill
	skill.Reference = map[string]any{"type": "python", "import": "websearch"}
	skill.Arguments = map[string]any{"query": "string"}
	state.Entries[RefinementKindSkill][skill.ID] = skill
	state.Refinements = []HarnessRefinementEvent{{ID: "r1", Trigger: "review", Changes: []string{"create skill:search"}, Outcome: "works", Evidence: "evidence", CreatedAt: "first"}}
	flags := HarnessDigestRenderFlags{IncludeIPythonExamples: true, IncludeRefineExamples: true}
	baseline := HarnessDigestFingerprint(&state, flags)
	if baseline != HarnessDigestFingerprint(&state, flags) {
		t.Fatal("fingerprint is not stable")
	}
	changed := state
	changed.Entries = map[RefinementKind]map[string]HarnessEntry{RefinementKindPrompt: {}, RefinementKindMemory: {}, RefinementKindSkill: {}, RefinementKindSubagent: {}, RefinementKindFactory: {}}
	changedSkill := skill
	changedSkill.Metadata = map[string]any{"ignored": true}
	changed.Entries[RefinementKindSkill][skill.ID] = changedSkill
	changed.Refinements = append([]HarnessRefinementEvent(nil), state.Refinements...)
	changed.Refinements[0].Evidence = "different evidence"
	changed.Refinements[0].CreatedAt = "later"
	if got := HarnessDigestFingerprint(&changed, flags); got != baseline {
		t.Fatalf("unrendered fields changed the fingerprint: %s != %s", got, baseline)
	}
	changedSkill.Reference = map[string]any{"type": "python", "import": "other"}
	changed.Entries[RefinementKindSkill][skill.ID] = changedSkill
	if HarnessDigestFingerprint(&changed, flags) == baseline {
		t.Fatal("rendered skill contract did not change the fingerprint")
	}
}

func makeRankedHarnessEntry(id, title, content string) HarnessEntry {
	scope := HarnessScopeGlobal
	return HarnessEntry{ID: id, Kind: RefinementKindMemory, Title: title, Content: content, Path: "general", Scope: &scope, Reference: map[string]any{}, Arguments: map[string]any{}, Metadata: map[string]any{}, Version: 1}
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
