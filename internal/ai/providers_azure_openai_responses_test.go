package ai

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAzureResponsesStreamPreservesTerminalUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}}\n\n"))
	}))
	defer server.Close()
	key := "offline-test"
	model := Model{ID: "test", Api: APIAzureOpenAIResponses, Provider: "azure-openai-responses", BaseURL: server.URL}
	_, message := streamEvents(t, (AzureOpenAIResponsesProvider{}).Stream(model, Context{}, &StreamOptions{APIKey: &key}))
	if message == nil || message.ErrorMessage != nil {
		t.Fatalf("stream failed: %#v", message)
	}
	if message.Usage.Input != 100 || message.Usage.Output != 20 || message.Usage.TotalTokens != 120 {
		t.Fatalf("usage = %#v", message.Usage)
	}
}

func TestResolveAzureResponsesURL(t *testing.T) {
	got, err := ResolveAzureResponsesURL("", "", "acct", "2025-01-01-preview")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://acct.openai.azure.com/openai/v1/responses?api-version=2025-01-01-preview"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
func TestParseDeploymentNameMap(t *testing.T) {
	got := ParseDeploymentNameMap(" gpt-5 = deploy-a,broken,other=deploy-b")
	if got["gpt-5"] != "deploy-a" || got["other"] != "deploy-b" || len(got) != 2 {
		t.Fatalf("unexpected mapping %#v", got)
	}
}

func TestBuildAzureResponsesParamsPreservesPresentEmptySessionID(t *testing.T) {
	params := BuildAzureResponsesParams("deployment", nil, map[string]any{"session_id": ""})
	if value, ok := params["prompt_cache_key"]; !ok || value != "" {
		t.Fatalf("prompt_cache_key = %#v, present = %t; want present empty string", value, ok)
	}
}
