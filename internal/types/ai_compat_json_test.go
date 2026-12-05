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

func TestModelCompatFromKindRequiresExactlyOneVariant(t *testing.T) {
	if _, err := ModelCompatFromKind(CompatKind{}); err == nil {
		t.Fatal("accepted empty compat kind")
	}
	anthropic := &AnthropicMessagesCompat{}
	responses := &OpenAiResponsesCompat{}
	if _, err := ModelCompatFromKind(CompatKind{AnthropicMessages: anthropic, OpenAiResponses: responses}); err == nil {
		t.Fatal("accepted multiple compat variants")
	}
}

func TestModelCompatKindRoundTripsTypedCompletions(t *testing.T) {
	field := MaxTokensFieldMaxTokens
	original := CompatKind{OpenAiCompletions: &OpenAiCompletionsCompat{MaxTokensField: &field}}
	compat, err := ModelCompatFromKind(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := compat.Kind()
	if err != nil {
		t.Fatal(err)
	}
	if decoded.OpenAiCompletions == nil || decoded.OpenAiCompletions.MaxTokensField == nil || *decoded.OpenAiCompletions.MaxTokensField != MaxTokensFieldMaxTokens {
		t.Fatalf("decoded=%+v", decoded)
	}
}
