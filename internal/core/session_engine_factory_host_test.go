package core

import (
	"path/filepath"
	"testing"
)

func TestFactoryModelSelectorsReadDAGWhenMachineIsNull(t *testing.T) {
	dir := t.TempDir()
	_, _, err := UpdateHarnessState(dir, HarnessScopeLocal, func(state *HarnessState) any {
		if state.Entries == nil {
			state.Entries = map[RefinementKind]map[string]HarnessEntry{}
		}
		if state.Entries[RefinementKindFactory] == nil {
			state.Entries[RefinementKindFactory] = map[string]HarnessEntry{}
		}
		state.Entries[RefinementKindFactory]["workflow"] = HarnessEntry{
			ID: "workflow", Kind: RefinementKindFactory,
			Arguments: map[string]any{
				"machine": nil,
				"dag":     map[string]any{"states": []any{map[string]any{"subagent": map[string]any{"model": "provider/model"}}}},
			},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	host := NewFactoryHost(FactoryHostConfig{AgentDir: t.TempDir(), GlobalHarnessDir: filepath.Join(t.TempDir(), "global"), LocalHarnessDir: &dir})
	got := host.specModelSelectors("local:workflow")
	if len(got) != 1 || got[0] != "provider/model" {
		t.Fatalf("selectors = %#v", got)
	}
}

func TestFactoryActivityRequestNormalizesOptionalIDsAndBoundsAllTimeouts(t *testing.T) {
	blank := "  "
	req, err := ParseFactoryActivityRequest("graph", &blank, &blank, nil)
	if err != nil || req.RunID != nil || req.SpecID != nil {
		t.Fatalf("graph request = %#v, %v", req, err)
	}
	timeout := uint64(60001)
	if _, err := ParseFactoryActivityRequest("graph", nil, nil, &timeout); err == nil {
		t.Fatal("graph accepted an over-limit timeout")
	}
}
