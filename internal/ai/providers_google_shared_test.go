package ai

import "testing"

func TestGoogleModelClassification(t *testing.T) {
	for _, id := range []string{"gemini-3-pro", "gemini-3.5-pro-preview", "x/gemini-3.5-pro"} {
		if !isGemini3ProModel(id) {
			t.Fatalf("not classified: %s", id)
		}
	}
	for _, id := range []string{"gemma-4-it", "gemma4"} {
		if !isGemma4Model(id) {
			t.Fatalf("not gemma: %s", id)
		}
	}
	if usesGoogleThinkingLevels("gemini-2.5-flash") || !usesGoogleThinkingLevels("gemini-3-pro") {
		t.Fatal("thinking protocol mismatch")
	}
	if got := mapGoogleToolChoice("any"); got != "ANY" {
		t.Fatal(got)
	}
}
