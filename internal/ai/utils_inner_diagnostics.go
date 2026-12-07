package ai

import (
	"encoding/json"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

func DiagnosticsNowMS() uint64 {
	n := time.Now().UnixMilli()
	if n < 0 {
		return 0
	}
	return uint64(n)
}
func CreateAssistantMessageDiagnostic(diagnosticType string, err *types.DiagnosticErrorInfo, details json.RawMessage) types.AssistantMessageDiagnostic {
	out := types.AssistantMessageDiagnostic{Type: diagnosticType, Timestamp: DiagnosticsNowMS(), Error: err}
	var obj types.OrderedObject
	if json.Unmarshal(details, &obj) == nil && obj.Values != nil {
		out.Details = obj
	}
	return out
}
func AppendAssistantMessageDiagnostic(message *types.AssistantMessage, diagnostic types.AssistantMessageDiagnostic) {
	message.Diagnostics = append(message.Diagnostics, diagnostic)
}
