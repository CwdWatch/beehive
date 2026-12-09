package ai

import (
	"strings"
	"testing"
)

func TestHTTPFailurePreservesUnstructuredBody(t *testing.T) {
	err := ProviderErrorFromHTTPStatusBody(400, "model does not support images", nil)
	if got := FormatStreamFailureMessage(&err); !strings.Contains(got, "model does not support images") {
		t.Fatalf("provider detail lost: %q", got)
	}
}
