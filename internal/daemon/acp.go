package daemon

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
)

func AcpInternalError(id any, details string) map[string]any {
	return ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": details})
}

// AcpSameCwd matches paths canonically, then falls back to file identity for
// equivalent mount paths.
func AcpSameCwd(requested, actual string) bool {
	left, err := filepath.Abs(requested)
	if err != nil {
		left = requested
	}
	right, err := filepath.Abs(actual)
	if err != nil {
		right = actual
	}
	left, err = filepath.EvalSymlinks(left)
	if err != nil {
		left = filepath.Clean(left)
	}
	right, err = filepath.EvalSymlinks(right)
	if err != nil {
		right = filepath.Clean(right)
	}
	if left == right {
		return true
	}
	a, e1 := os.Stat(left)
	b, e2 := os.Stat(right)
	return e1 == nil && e2 == nil && os.SameFile(a, b)
}

// AcpTurnFailureError carries the host retry contract for an exhausted prompt.
func AcpTurnFailureError(id any, failure, details string) map[string]any {
	c := core.ClassifyErrorMessage(failure)
	contextOverflow := ai.ErrorMessageHasOverflow(failure)
	category := c.Category
	switch category {
	case "rate_limited":
		category = "rate_limit"
	case "authentication_rejected":
		category = "authentication"
	case "network_error":
		category = "network"
	}
	kind := category
	if contextOverflow {
		kind = "context_limit"
		category = kind
	} else if isAcpModelTransport(failure, c) {
		kind = "model_transport"
	}
	if kind == "" || kind == "unknown" {
		kind = "other"
	}
	if category == "" || category == "unknown" {
		category = "other"
	}
	return ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": details, "kind": kind, "category": category, "retryable": kind == "model_transport"})
}
func isAcpModelTransport(message string, c core.ErrorClassification) bool {
	if c.HTTPStatus != nil {
		return false
	}
	if c.Subtype == "timeout" || c.Subtype == "network_error" {
		return true
	}
	low := strings.ToLower(message)
	for _, signature := range []string{"econnreset", "connection reset", "stream_drop", "stream drop", "connection error", "unable to connect", "fetch failed", "request timed out"} {
		if strings.Contains(low, signature) {
			return true
		}
	}
	return false
}
