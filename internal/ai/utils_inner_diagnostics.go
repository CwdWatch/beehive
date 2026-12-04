package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"sort"
	"time"
)

func NowMS() uint64 {
	n := time.Now().UnixMilli()
	if n < 0 {
		return 0
	}
	return uint64(n)
}
func CreateAssistantMessageDiagnostic(diagnosticType string, err *types.DiagnosticErrorInfo, details json.RawMessage) types.AssistantMessageDiagnostic {
	out := types.AssistantMessageDiagnostic{Type: diagnosticType, Timestamp: NowMS(), Error: err}
	var obj map[string]json.RawMessage
	if json.Unmarshal(details, &obj) == nil && obj != nil {
		out.Details = types.NewOrderedObject()
		for k, v := range obj {
			out.Details.Set(k, v)
		}
	}
	return out
}
func AppendAssistantMessageDiagnostic(message *types.AssistantMessage, diagnostic types.AssistantMessageDiagnostic) {
	message.Diagnostics = append(message.Diagnostics, diagnostic)
}
