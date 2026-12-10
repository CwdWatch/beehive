package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestClassifyStreamFailureAndMessage(t *testing.T) {
	cases := []struct {
		typ    string
		status uint16
		want   StreamFailureKind
	}{
		{"refusal", 0, StreamFailureRefusal}, {"SAFETY", 0, StreamFailureSafety}, {"overloaded_error", 0, StreamFailureOverloaded}, {"other", 529, StreamFailureOverloaded}, {"usage_not_included", 0, StreamFailureRateLimit}, {"authentication_error", 0, StreamFailureAuth}, {"forbidden", 0, StreamFailurePermission}, {"invalid_request_error", 0, StreamFailureInvalidRequest}, {"api_error", 0, StreamFailureServerError}, {"insufficient_credits", 402, StreamFailurePaymentRequired}, {"other", 0, StreamFailureUnknown},
	}
	for _, c := range cases {
		var typ *string
		if c.typ != "" {
			typ = &c.typ
		}
		var status *uint16
		if c.status != 0 {
			status = &c.status
		}
		if got := ClassifyStreamFailure(typ, status); got != c.want {
			t.Errorf("ClassifyStreamFailure(%q,%d)=%s; want %s", c.typ, c.status, got, c.want)
		}
	}
	typ := "overloaded_error"
	status := uint16(529)
	rid := "req_abc"
	info := StreamFailureInfo{Kind: StreamFailureOverloaded, ProviderErrorType: &typ, Status: &status, RequestID: &rid}
	detail := "slow down"
	if got, want := StreamFailureMessage(&info, &detail), "Provider overloaded (overloaded_error, 529): slow down [request_id: req_abc]"; got != want {
		t.Fatalf("message %q; want %q", got, want)
	}
}
func TestStopReasonAndTruncate(t *testing.T) {
	raw := "refusal"
	e := StreamFailureFromStopReason(&raw, nil)
	if e.Info.Kind != StreamFailureRefusal || e.Message != "Model refused to respond (refusal)" {
		t.Fatalf("unexpected failure: %#v", e)
	}
	missing := StreamFailureFromStopReason(nil, nil)
	if missing.Message != "Provider stream failed: stream ended with an error and no stop reason" {
		t.Fatal(missing.Message)
	}
	long := strings.Repeat("x", 2500)
	got := TruncateRawPayload(long)
	if len([]rune(got)) != 2001 || !strings.HasSuffix(got, "…") {
		t.Fatalf("bad truncation (%d)", len([]rune(got)))
	}
}
func TestHTTPFailureMessageClassification(t *testing.T) {
	cases := []struct {
		message string
		want    StreamFailureKind
	}{
		{"upstream overloaded", StreamFailureOverloaded},
		{"rate_limit reached", StreamFailureRateLimit},
		{"authentication failed", StreamFailureUnknown},
		{"access denied", StreamFailureUnknown},
	}
	for _, tc := range cases {
		e := &ProviderError{Kind: "http", HTTP: &StreamFailureProviderHttpError{Message: tc.message}}
		if got := ExtractStreamFailureInfo(e).Kind; got != tc.want {
			t.Errorf("%q: got %s, want %s", tc.message, got, tc.want)
		}
	}
	accessDenied := "access denied"
	if got := ClassifyStreamFailure(&accessDenied, nil); got != StreamFailurePermission {
		t.Errorf("structured access denied: got %s, want %s", got, StreamFailurePermission)
	}
}

func TestHTTPFailureExtraction(t *testing.T) {
	status := uint16(429)
	body := `{"error":{"type":"rate_limit_error","message":"slow"}}`
	e := &StreamFailureProviderHttpError{Status: &status, Body: &body, Headers: map[string]string{"X-Request-Id": "req"}}
	p := &ProviderError{Kind: "http", HTTP: e}
	info := ExtractStreamFailureInfo(p)
	if info.Kind != StreamFailureRateLimit || info.RequestID == nil || *info.RequestID != "req" {
		t.Fatalf("unexpected info %#v", info)
	}
	info, detail := extractHTTP(p.HTTP)
	if got := StreamFailureMessage(&info, detail); got != "Provider rate limit exceeded (rate_limit_error, 429): slow [request_id: req]" {
		t.Fatal(got)
	}
}

func TestProviderErrorFromStatusAndRecordRedaction(t *testing.T) {
	status := uint16(400)
	err := ProviderErrorFromHTTPStatusBody(status, `{"error":{"type":"invalid_request_error","message":"bad input"}}`, nil)
	if got := err.Error(); got != "Provider rejected the request (invalid_request_error, 400): bad input" {
		t.Fatalf("message %q", got)
	}
	reason := "refusal"
	refusal, _ := json.Marshal(map[string]any{"type": "refusal", "explanation": "secret"})
	out := types.AssistantMessage{StopReason: types.StopReasonError, ErrorMessage: ptr("provider leak"), StopReasonRaw: &reason, Rest: types.NewOrderedObject()}
	out.Rest.Set(RefusalDetailsKey, refusal)
	SetLogSink(func(entry LogEntry) {
		if entry.Msg != "provider stream failure" {
			t.Errorf("unexpected log: %#v", entry)
		}
		if entry.Fields["cause"] != nil {
			t.Errorf("redacted cause leaked: %#v", entry.Fields["cause"])
		}
	})
	defer SetLogSink(nil)
	refusalErr := ProviderError{Kind: "stream_failure", Failure: StreamFailureFromStopReason(&reason, nil)}
	RecordStreamFailure("p", "m", "a", &out, &refusalErr)
	if out.StopReason != types.StopReasonStop || out.ErrorMessage != nil || out.StopReasonRaw != nil {
		t.Fatalf("failure not redacted: %#v", out)
	}
	if len(out.Content) != 1 || out.Content[0].Text == nil || out.Content[0].Text.Text != providerBlockedMessage {
		t.Fatalf("unexpected content: %#v", out.Content)
	}
	if _, ok := out.Rest.Values[RefusalDetailsKey]; ok {
		t.Fatal("refusal details remain in message rest")
	}
	if len(out.Diagnostics) != 1 || out.Diagnostics[0].Error != nil {
		t.Fatalf("unexpected diagnostics: %#v", out.Diagnostics)
	}
}
func TestStreamDropFailureDetails(t *testing.T) {
	e := StreamDropFailure(OpenStreamBlockToolCall)
	if e.Info.Kind != StreamFailureStreamDrop || e.Info.ProviderErrorType == nil || *e.Info.ProviderErrorType != "stream_drop" {
		t.Fatalf("unexpected info %#v", e.Info)
	}
	if !strings.Contains(e.Message, "inside a tool-call block") {
		t.Fatal(e.Message)
	}
}

func TestTruncateRawPayloadKeepsUTF8Boundary(t *testing.T) {
	raw := strings.Repeat("a", 1999) + "🔥" + "x"
	got := TruncateRawPayload(raw)
	if !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, strings.Repeat("a", 1999)) || strings.Contains(got, "🔥") {
		t.Fatalf("unexpected truncation %q", got)
	}
}

func TestSDKHTTPRetryAfterReachesFailureDiagnostic(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    uint64
	}{
		{"milliseconds", map[string]string{"Retry-After-Ms": "1250", "Retry-After": "9"}, 1250},
		{"seconds", map[string]string{"Retry-After": "1.5"}, 1500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cause := openaiHTTPError(429, `{"error":{"type":"rate_limit_error","message":"slow"}}`, tc.headers)
			writer, _ := NewAssistantMessageEventStream()
			output := types.AssistantMessage{Rest: types.NewOrderedObject()}
			failOpenAICompletionStream(writer, &output, &Model{}, cause, nil)
			if len(output.Diagnostics) != 1 {
				t.Fatalf("diagnostics: %#v", output.Diagnostics)
			}
			diagnostic := output.Diagnostics[0]
			if diagnostic.Type != "provider_stream_failure" {
				t.Fatalf("diagnostic type: %q", diagnostic.Type)
			}
			var info StreamFailureInfo
			raw, err := json.Marshal(diagnostic.Details)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &info); err != nil {
				t.Fatal(err)
			}
			if info.Kind != StreamFailureRateLimit || info.RetryAfterMS == nil || *info.RetryAfterMS != tc.want {
				t.Fatalf("failure info: %#v; want rate limit and %d ms", info, tc.want)
			}
		})
	}
}

func TestSDKHTTPFailureMetadataPrecedence(t *testing.T) {
	status := uint16(429)
	headers := map[string]string{
		"x-request-id":   "secondary",
		"Request-Id":     "primary",
		"Retry-After-Ms": "invalid",
		"Retry-After":    "1.5",
	}
	failure := &ProviderError{Kind: "http", HTTP: &StreamFailureProviderHttpError{Status: &status, Headers: headers}}
	for i := 0; i < 100; i++ {
		info := ExtractStreamFailureInfo(failure)
		if info.RequestID == nil || *info.RequestID != "primary" || info.RetryAfterMS == nil || *info.RetryAfterMS != 1500 {
			t.Fatalf("unexpected metadata: %#v", info)
		}
	}
	requestID, retry := "explicit", uint64(42)
	failure.HTTP.RequestID, failure.HTTP.RetryAfterMS = &requestID, &retry
	info := ExtractStreamFailureInfo(failure)
	if info.RequestID == nil || *info.RequestID != requestID || info.RetryAfterMS == nil || *info.RetryAfterMS != retry {
		t.Fatalf("explicit metadata not preferred: %#v", info)
	}
}
