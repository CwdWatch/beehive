package ai

import (
	"strings"
	"testing"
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
func TestHTTPFailureExtraction(t *testing.T) {
	status := uint16(429)
	body := `{"error":{"type":"rate_limit_error","message":"slow"}}`
	e := &StreamFailureProviderHttpError{Status: &status, Body: &body, Headers: map[string]string{"X-Request-Id": "req"}}
	p := &ProviderError{Kind: "http", HTTP: e}
	info := ExtractStreamFailureInfo(p)
	if info.Kind != StreamFailureRateLimit || info.RequestID == nil || *info.RequestID != "req" {
		t.Fatalf("unexpected info %#v", info)
	}
	if got := FormatStreamFailureMessage(p); got != "Provider rate limit exceeded (rate_limit_error, 429): slow [request_id: req]" {
		t.Fatal(got)
	}
}
