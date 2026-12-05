package ai

import (
	"errors"
	"testing"
)

func TestOpenAISDKErrorMessage(t *testing.T) {
	for _, test := range []struct {
		status uint16
		body   string
		want   string
	}{
		{400, `{"error":{"message":"prompt is too long"}}`, "400 prompt is too long"},
		{429, `{"error":{"message":"Rate limit","type":"rate_limit_error"}}`, "429 Rate limit"},
		{500, "upstream exploded", "500 upstream exploded"},
		{400, `{"detail":"bad request"}`, "400 status code (no body)"},
		{400, "", "400 status code (no body)"},
		{400, `{"error":{"code":"x"}}`, `400 {"code":"x"}`},
		{400, `{"error":{"message":""}}`, `400 {"message":""}`},
		{400, `{"error":{"message":42}}`, "400 42"},
		{400, `{"error":{"message":{"detail":"bad"}}}`, `400 {"detail":"bad"}`},
		{400, `{"error":{"message":["bad",null,"request"]}}`, `400 ["bad",null,"request"]`},
		{400, `{"error":null}`, "400 status code (no body)"},
		{400, "  ", "400   "},
	} {
		if got := OpenAISDKErrorMessage(test.status, test.body); got != test.want {
			t.Errorf("OpenAISDKErrorMessage(%d, %q) = %q, want %q", test.status, test.body, got, test.want)
		}
	}
}

func TestOpenAIHTTPErrorRetainsStructuredResponse(t *testing.T) {
	headers := map[string]string{"x-request-id": "req_1"}
	err := openaiHTTPError(400, `{"error":{"message":"bad"}}`, headers)
	headers["x-request-id"] = "changed"
	httpErr, ok := err.(*openAICompletionHTTPError)
	if !ok {
		t.Fatalf("error type = %T, want *openAICompletionHTTPError", err)
	}
	if httpErr.Error() != "400 bad" || httpErr.Status != 400 || httpErr.Body != `{"error":{"message":"bad"}}` || httpErr.Headers["x-request-id"] != "req_1" {
		t.Fatalf("structured error = %#v", httpErr)
	}
}

func TestOpenRouterRawMetadataMatchesJavaScriptTruthyStringification(t *testing.T) {
	for _, test := range []struct {
		body string
		want *string
	}{
		{`{"error":{"metadata":{"raw":"extra context"}}}`, stringPointer("extra context")},
		{`{"error":{"metadata":{"raw":{"detail":"bad"}}}}`, stringPointer("[object Object]")},
		{`{"error":{"metadata":{"raw":[1,null,"x"]}}}`, stringPointer("1,,x")},
		{`{"error":{"metadata":{"raw":""}}}`, nil},
		{`{"error":{"metadata":{"raw":0}}}`, nil},
		{`{"error":{"metadata":{"raw":false}}}`, nil},
	} {
		got := openrouterRawMetadata(openaiHTTPError(400, test.body, nil))
		if (got == nil) != (test.want == nil) || got != nil && *got != *test.want {
			t.Errorf("openrouterRawMetadata(%s) = %v, want %v", test.body, got, test.want)
		}
	}
	if got := openrouterRawMetadata(errors.New("boom")); got != nil {
		t.Fatalf("metadata from non-HTTP error = %q, want nil", *got)
	}
	if got := openrouterRawMetadata(openaiHTTPError(400, `{"error":{"metadata":{"raw":"hidden"}}} trailing`, nil)); got != nil {
		t.Fatalf("metadata from invalid JSON = %q, want nil", *got)
	}
}
