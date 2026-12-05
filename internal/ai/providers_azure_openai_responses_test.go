package ai

import "testing"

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
