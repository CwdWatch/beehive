package daemon

import (
	"os"
	"path/filepath"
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
