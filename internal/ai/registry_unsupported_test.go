package ai

import (
	"strings"
	"testing"
)

func TestUnsupportedBuiltinAPIsReturnError(t *testing.T) {
	for _, api := range []string{"bedrock-converse-stream", "google-generative-ai", "google-vertex", "azure-openai-responses", "mistral-conversations"} {
		t.Run(api, func(t *testing.T) {
			_, err := Stream(&Model{Api: api}, &Context{}, nil)
			if err == nil || !strings.Contains(err.Error(), api) {
				t.Fatalf("Stream error = %v, want an error identifying %s", err, api)
			}
		})
	}
}
