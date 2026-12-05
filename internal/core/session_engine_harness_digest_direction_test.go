package core

import (
	"reflect"
	"strings"
	"testing"
)

func TestRecentMessageTextsNewestFirst(t *testing.T) {
	tests := []struct {
		name        string
		texts, want []string
	}{
		{"empty", nil, nil},
		{"short", []string{"a", "b"}, []string{"b", "a"}},
		{"exact", []string{"a", "b", "c", "d"}, []string{"d", "c", "b", "a"}},
		{"long", []string{"a", "b", "c", "d", "e", "f"}, []string{"f", "e", "d", "c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := recentMessageTextsNewestFirst(tt.texts); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

var distinctDigestTexts = []string{
	"alpha anchor oldest turn",
	"bravo beacon reply",
	"charlie candle third turn",
	"delta dagger reply",
	"echo ember fifth turn",
	"foxtrot frontier newest reply",
}

func baseDigestSelectionTerms(texts []string) HarnessQueryTerms {
	count := len(texts)
	if count > 4 {
		count = 4
	}
	base := make([]string, count)
	for i := range base {
		base[i] = texts[count-i-1]
	}
	return DigestQueryTerms(nil, base)
}

func digestDirectionState(t *testing.T, dir string) {
	t.Helper()
	state := EmptyHarnessState()
	for _, entry := range []HarnessEntry{
		makeRankedHarnessEntry("aaa_alpha", "alpha anchor notes", "the alpha anchor checklist lives here"),
		makeRankedHarnessEntry("zzz_foxtrot", "foxtrot frontier notes", "the foxtrot frontier checklist lives here"),
	} {
		state.Entries[RefinementKindMemory][entry.ID] = entry
	}
	if _, err := SaveHarnessState(dir, state); err != nil {
		t.Fatal(err)
	}
}

func TestDigestTermsRankNewestFourTexts(t *testing.T) {
	terms := DigestQueryTerms(nil, recentMessageTextsNewestFirst(distinctDigestTexts))
	for term, want := range map[string]float64{"foxtrot": 2, "echo": 1.5, "delta": 1, "charlie": 1} {
		if got, ok := terms[term]; !ok || got != want {
			t.Errorf("term %q has weight %v (present %t), want %v", term, got, ok, want)
		}
	}
	for _, term := range []string{"alpha", "bravo"} {
		if _, ok := terms[term]; ok {
			t.Errorf("oldest text term %q remained in the query: %v", term, terms)
		}
	}
}

func TestDigestDirectionDifferentialAcrossWindowShapes(t *testing.T) {
	identical := []string{"uniform repeated window text", "uniform repeated window text", "uniform repeated window text", "uniform repeated window text", "uniform repeated window text", "uniform repeated window text"}
	shapes := [][]string{
		{"solo opening turn"},
		{distinctDigestTexts[0], distinctDigestTexts[1]},
		{distinctDigestTexts[0], distinctDigestTexts[1], distinctDigestTexts[2], distinctDigestTexts[3]},
		identical,
	}
	for i, texts := range shapes {
		got := DigestQueryTerms(nil, recentMessageTextsNewestFirst(texts))
		if want := baseDigestSelectionTerms(texts); !reflect.DeepEqual(got, want) {
			t.Errorf("coinciding window shape %d produced %v, want %v", i, got, want)
		}
	}
	oldest := baseDigestSelectionTerms(distinctDigestTexts)
	newest := DigestQueryTerms(nil, recentMessageTextsNewestFirst(distinctDigestTexts))
	if reflect.DeepEqual(oldest, newest) {
		t.Fatal("distinct six-text windows should select different terms")
	}

	dir := t.TempDir()
	digestDirectionState(t, dir)
	context := HarnessDigestContext{GlobalDir: dir, IncludeIPython: true}
	oldRender := renderDigestWithFingerprint(&context, oldest)
	newRender := renderDigestWithFingerprint(&context, newest)
	if oldRender.Digest == newRender.Digest {
		t.Fatal("different selected windows should change digest relevance ordering")
	}
	if oldRender.StateFingerprint != newRender.StateFingerprint {
		t.Fatal("query terms should not affect the state fingerprint")
	}
}

func TestDigestRanksNewestTextsMemoryFirst(t *testing.T) {
	dir := t.TempDir()
	digestDirectionState(t, dir)
	inputs := HarnessDigestInputs{
		Context: HarnessDigestContext{GlobalDir: dir, IncludeIPython: true},
		Terms:   DigestQueryTerms(nil, recentMessageTextsNewestFirst(distinctDigestTexts)),
	}
	digest := inputs.Render()
	newest := strings.Index(digest, "foxtrot frontier notes")
	oldest := strings.Index(digest, "alpha anchor notes")
	if newest < 0 || oldest < 0 || newest >= oldest {
		t.Fatalf("newest memory should rank first; indexes newest=%d oldest=%d, digest=%s", newest, oldest, digest)
	}
}
