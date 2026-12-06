package daemon

import (
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
)

func AcpInternalError(id any, details string) map[string]any {
	return ErrorResponse(id, INTERNAL_ERROR, "Internal error", map[string]any{"details": details})
}

// AcpSameCwd matches paths canonically, then falls back to file identity for
// equivalent mount paths.
func AcpSameCwd(requested, actual string) bool {
	canonical := func(path string) string {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			if absolute, err := filepath.Abs(resolved); err == nil {
				return absolute
			}
		}
		return path
	}
	left := canonical(requested)
	right := canonical(actual)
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
	} else if c.IsModelTransport() {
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
