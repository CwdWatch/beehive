package daemon

import "fmt"

// AcpCancelledResponse is the ACP prompt result for a cancelled turn.
func AcpCancelledResponse(id any) map[string]any {
	return AcpJSONRPCResponse(id, map[string]any{"stopReason": "cancelled"})
}

// AcpPromptBlockError returns the invalid-params frame used when an ACP
// prompt contains an unsupported or malformed block.
func AcpPromptBlockError(id any, reason error) map[string]any {
	message := "invalid prompt block"
	if reason != nil {
		message = reason.Error()
	}
	return ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": message})
}

// AcpTurnFailure renders a daemon prompt failure using the ACP error frame.
func AcpTurnFailure(id any, failure, message string) map[string]any {
	return ErrorResponse(id, INTERNAL_ERROR, fmt.Sprintf("%s: %s", failure, message), nil)
}
