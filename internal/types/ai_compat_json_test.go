package types

import (
	"encoding/json"
	"testing"
)

func TestCompatEnumsRejectUnknownValues(t *testing.T) {
	for _, raw := range []string{
		`{"maxTokensField":"max_tokens_per_second"}`,
		`{"thinkingFormat":"unknown"}`,
		`{"cacheControlFormat":"openai"}`,
	} {
		var compat OpenAiCompletionsCompat
		if err := json.Unmarshal([]byte(raw), &compat); err == nil {
			t.Fatalf("accepted compat %s", raw)
		}
	}
}

func TestModelCompatKindRoundTripsTypedCompletions(t *testing.T) {
	var raw OrderedObject
	if err := json.Unmarshal([]byte(`{"maxTokensField":"max_tokens"}`), &raw); err != nil {
		t.Fatal(err)
	}
	compat := ModelCompat{Raw: raw}
	decoded, err := compat.Kind()
	if err != nil {
		t.Fatal(err)
	}
	if decoded.OpenAiCompletions == nil || decoded.OpenAiCompletions.MaxTokensField == nil || *decoded.OpenAiCompletions.MaxTokensField != MaxTokensFieldMaxTokens {
		t.Fatalf("decoded=%+v", decoded)
	}
}
