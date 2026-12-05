package ai

import (
	"fmt"
	"testing"
)

func TestNgHTTP2CodeNameAndShape(t *testing.T) {
	if got := NgHTTP2CodeName(2); got != "NGHTTP2_INTERNAL_ERROR" {
		t.Fatalf("got %q", got)
	}
	if got := NgHTTP2CodeName(99); got != "NGHTTP2_UNKNOWN_99" {
		t.Fatalf("got %q", got)
	}
	tests := []struct {
		shape H2ErrorShape
		want  H2Failure
	}{{H2ErrorShape{Kind: H2RemoteGoAway, Code: 1}, H2Failure{Kind: H2FailureSessionClosed, Code: 1}}, {H2ErrorShape{Kind: H2RemoteReset, Reason: 2}, H2Failure{Kind: H2FailureStreamReset, Nghttp2Code: "NGHTTP2_INTERNAL_ERROR"}}, {H2ErrorShape{Kind: H2LibraryViolation}, H2Failure{Kind: H2FailureProtocol}}, {H2ErrorShape{Kind: H2IO}, H2Failure{Kind: H2FailureCanceled}}}
	for _, tc := range tests {
		if got := ClassifyH2Shape(tc.shape); got != tc.want {
			t.Errorf("ClassifyH2Shape(%+v)=%+v want %+v", tc.shape, got, tc.want)
		}
	}
	if got := ClassifyH2ErrorChain(fmt.Errorf("wrapped: %w", &H2TransportError{Shape: H2ErrorShape{Kind: H2RemoteGoAway, Code: 7}})); got != (H2Failure{Kind: H2FailureSessionClosed, Code: 7}) {
		t.Fatalf("chain result %+v", got)
	}
}
