package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestBedrockExceptionMessages(t *testing.T) {
	if got := bedrockExceptionMessage("ThrottlingException", "slow"); got != "Throttling error: slow" {
		t.Fatal(got)
	}
	if got := bedrockExceptionMessage("Other", "bad"); got != "Other: bad" {
		t.Fatal(got)
	}
}

func TestBedrockHTTPErrorParsing(t *testing.T) {
	got := bedrockHTTPError(403, `{"__type":"com.amazonaws#ThrottlingException","message":"slow"}`, nil)
	if got.Name != "ThrottlingException" || got.Message != "Throttling error: slow" {
		t.Fatalf("%+v", got)
	}
	fallback := bedrockHTTPError(500, "not-json", nil)
	if fallback.Name != "500" || fallback.Message != "500: UnknownError" {
		t.Fatalf("%+v", fallback)
	}
}

func TestBuildAdditionalBedrockThinkingConfig(t *testing.T) {
	model := &Model{ID: "us.anthropic.claude-opus-5-5-v1", Name: "Claude Opus 5.5", Reasoning: true}
	high := ThinkingLevelHigh
	adaptive := buildAdditionalBedrockModelRequestFields(model, &BedrockOptions{Reasoning: &high})
	if adaptive["thinking"].(map[string]any)["type"] != "adaptive" || adaptive["output_config"].(map[string]any)["effort"] != "high" {
		t.Fatalf("adaptive thinking = %#v", adaptive)
	}

	model = &Model{ID: "us.anthropic.claude-opus-4-5-v1", Name: "Claude Opus 4.5", Reasoning: true}
	customBudget := uint64(8192)
	budget := buildAdditionalBedrockModelRequestFields(model, &BedrockOptions{Reasoning: &high, ThinkingBudgets: &ThinkingBudgets{High: &customBudget}})
	if budget["thinking"].(map[string]any)["budget_tokens"] != customBudget || budget["anthropic_beta"] == nil {
		t.Fatalf("budget thinking = %#v", budget)
	}

	off := ThinkingLevelOff
	model = &Model{ID: "us.anthropic.claude-haiku-5-5-v1", Name: "Claude Haiku 5.5", Reasoning: true}
	disabled := buildAdditionalBedrockModelRequestFields(model, &BedrockOptions{Reasoning: &off})
	if disabled["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("disabled thinking = %#v", disabled)
	}
}

func TestBedrockStreamShapesRequestAndReportsHTTPError(t *testing.T) {
	t.Setenv("AWS_BEDROCK_SKIP_AUTH", "1")
	t.Setenv("AWS_BEDROCK_FORCE_HTTP1", "1")
	payloadCh := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/model/claude-opus-5/converse-stream" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if !strings.HasPrefix(r.Header.Get("authorization"), "AWS4-HMAC-SHA256 ") {
			t.Errorf("authorization = %q", r.Header.Get("authorization"))
		}
		if r.Header.Get("x-trace") != "trace-1" {
			t.Errorf("x-trace = %q", r.Header.Get("x-trace"))
		}
		if r.Header.Get("x-amzn-bedrock-request-metadata") != `{"trace":"request-1"}` {
			t.Errorf("request metadata header = %q", r.Header.Get("x-amzn-bedrock-request-metadata"))
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		payloadCh <- payload
		w.Header().Set("x-amzn-request-id", "request-1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"__type":"com.amazonaws#ThrottlingException","message":"slow"}`)
	}))
	defer server.Close()

	model := Model{ID: "claude-opus-5", Name: "Claude Opus 5", Api: APIBedrockConverseStream, Provider: "amazon-bedrock", BaseURL: server.URL, Reasoning: true, MaxTokens: 4096}
	input := Context{Messages: nil}
	maxTokens := uint64(1024)
	responseCh := make(chan ProviderResponse, 1)
	options := BedrockOptions{
		Base: StreamOptions{
			MaxTokens:  &maxTokens,
			Headers:    map[string]string{"X-Trace": "trace-1", "Authorization": "caller-value"},
			OnResponse: func(response ProviderResponse, _ *Model) { responseCh <- response },
		},
		RequestMetadata: map[string]string{"trace": "request-1"},
	}
	message, err := streamBedrock(&model, &input, &options).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if message.StopReason != StopReasonError || message.ErrorMessage == nil || *message.ErrorMessage != "Throttling error: slow" {
		t.Fatalf("message = %#v", message)
	}
	response := <-responseCh
	payload := <-payloadCh
	if response.Status != http.StatusTooManyRequests {
		t.Fatalf("response status = %d", response.Status)
	}
	if response.Headers["x-amzn-request-id"] != "request-1" {
		t.Fatalf("response headers = %#v", response.Headers)
	}
	if payload["modelId"] != model.ID {
		t.Fatalf("payload modelId = %#v", payload["modelId"])
	}
	metadata, ok := payload["requestMetadata"].(map[string]any)
	if !ok || metadata["trace"] != "request-1" {
		t.Fatalf("payload requestMetadata = %#v", payload["requestMetadata"])
	}
	if _, ok := payload["inferenceConfig"]; !ok {
		t.Fatalf("payload missing inferenceConfig: %#v", payload)
	}
}

func TestBedrockCallerHeadersAndMetadataAreCanonical(t *testing.T) {
	options := BedrockOptions{
		Base: StreamOptions{Headers: map[string]string{
			"X-Custom-Gateway": "b",
			"x-custom-gateway": "a",
			"X-Session-Id":     "conversation",
			"Content-Type":     "text/plain",
			"authorization":    "Bearer caller",
		}},
		RequestMetadata: map[string]string{"team": "a"},
	}
	want := [][2]string{{"x-custom-gateway", "a"}, {"x-session-id", "conversation"}}
	if got := bedrockCallerHeaders(&options); !reflect.DeepEqual(got, want) {
		t.Fatalf("caller headers = %#v, want %#v", got, want)
	}
	want = [][2]string{{"x-amzn-bedrock-request-metadata", `{"team":"a"}`}, {"x-custom-gateway", "a"}, {"x-session-id", "conversation"}}
	if got := bedrockExtraSignedHeaders(&options); !reflect.DeepEqual(got, want) {
		t.Fatalf("signed headers = %#v, want %#v", got, want)
	}
}
