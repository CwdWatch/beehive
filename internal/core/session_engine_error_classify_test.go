package core

import "testing"

func TestClassifyErrorMessagePrefersBoundedHTTPStatus(t *testing.T) {
	classified := ClassifyErrorMessage("API Error: 429 rate limit exceeded")
	if classified.Subtype != "rate_limited" || classified.Category != "rate_limit" || classified.ClassificationSource != "http_status" || !classified.Retryable || classified.HTTPStatus == nil || *classified.HTTPStatus != 429 || classified.SafeMessage != nil {
		t.Fatalf("classification = %#v", classified)
	}
	billing := ClassifyErrorMessage("provider returned 402")
	if billing.Subtype != "insufficient_balance" || billing.Category != "other" || !billing.Retryable {
		t.Fatalf("402 classification = %#v", billing)
	}
}

func TestBoundedHTTPStatusRejectsDurationsAndLargerNumbers(t *testing.T) {
	for _, message := range []string{"error 4012 nope", "14043", "timed out after 500ms", "retry in 429s", "wait 30m"} {
		if got := boundedHTTPStatus(message); got != nil {
			t.Errorf("boundedHTTPStatus(%q) = %d, want nil", message, *got)
		}
	}
	if got := boundedHTTPStatus("error 503 unavailable"); got == nil || *got != 503 {
		t.Fatalf("boundedHTTPStatus(503) = %v, want 503", got)
	}
}

func TestClassifyErrorMessageUsesSafeCodeWithoutUploadingRawText(t *testing.T) {
	message := "ECONNRESET while streaming: user-secret-token"
	classified := ClassifyErrorMessage(message)
	if classified.Subtype != "network_error" || classified.Category != "network" || classified.ClassificationSource != "typed_error" || classified.Code == nil || *classified.Code != "ECONNRESET" || classified.SafeMessage != nil {
		t.Fatalf("classification = %#v", classified)
	}
	if classified.IsModelTransport() == false || classified.HTTPStatus != nil {
		t.Fatalf("model-transport classification = %#v", classified)
	}
	if classified.Diagnostic == message || classified.Diagnostic == "user-secret-token" {
		t.Fatalf("diagnostic leaked input: %q", classified.Diagnostic)
	}
	lower := ClassifyErrorMessage("request failed: econnreset during stream")
	if lower.Code == nil || *lower.Code != "ECONNRESET" {
		t.Fatalf("lowercase code = %#v", lower.Code)
	}
}

func TestClassifyErrorMessageRecognizesOnlyReviewedLiteralText(t *testing.T) {
	classified := ClassifyErrorMessage("Provider rate limit exceeded")
	if classified.Subtype != "rate_limited" || classified.ClassificationSource != "reviewed_message" || classified.SafeMessage == nil || *classified.SafeMessage != [2]string{"reviewed_literal", "Provider rate limit exceeded"} {
		t.Fatalf("reviewed literal classification = %#v", classified)
	}
	nearMiss := ClassifyErrorMessage("Provider rate limit exceeded!")
	if nearMiss.Subtype != "unknown" || nearMiss.SafeMessage != nil || nearMiss.ClassificationSource != "unknown" {
		t.Fatalf("near-miss classification = %#v", nearMiss)
	}
}

func TestClassifyErrorMessageTransportDisclosuresAndHTTPBoundary(t *testing.T) {
	for _, message := range []string{"Connection error. cause", "Request timed out: cause", "Stream closed with error code 2"} {
		classified := ClassifyErrorMessage(message)
		if classified.ClassificationSource != "transport_disclosure" || !classified.IsModelTransport() {
			t.Errorf("classification(%q) = %#v", message, classified)
		}
	}
	if classified := ClassifyErrorMessage("embedded: Connection error."); classified.Subtype != "unknown" || classified.IsModelTransport() {
		t.Fatalf("embedded disclosure classification = %#v", classified)
	}
	if classified := ClassifyErrorMessage("HTTP 408 timeout"); classified.Subtype != "timeout" || classified.IsModelTransport() {
		t.Fatalf("HTTP timeout classification = %#v", classified)
	}
	if classified := ClassifyErrorMessage("stream_drop"); classified.Category != "network" || !classified.Retryable || !classified.IsModelTransport() {
		t.Fatalf("stream-drop classification = %#v", classified)
	}
}
