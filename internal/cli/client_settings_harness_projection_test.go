package cli

import (
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestReadHarnessEntriesProjection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harness")
	_, _, err := core.UpdateHarnessState(dir, core.HarnessScopeGlobal, func(state *core.HarnessState) bool {
		for _, id := range []string{"z", "a"} {
			state.Entries[core.RefinementKindMemory][id] = core.HarnessEntry{ID: id, Kind: core.RefinementKindMemory, Title: id, Content: "c"}
		}
		state.Entries[core.RefinementKindPrompt]["p"] = core.HarnessEntry{ID: "p", Kind: core.RefinementKindPrompt, Title: "P", Content: "c"}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := readHarnessEntries(dir, core.HarnessScopeGlobal)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0]["id"] != "p" || got[1]["id"] != "a" || got[2]["id"] != "z" || got[0]["scope"] != "global" {
		t.Fatalf("got %#v", got)
	}
}
