package core

import "encoding/json"

var ImageMIMETypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}
var VideoMIMETypes = []string{"video/mp4", "video/webm"}

type KernelErrorInfo struct {
	Ename     string   `json:"ename"`
	Evalue    string   `json:"evalue"`
	Traceback []string `json:"traceback"`
}
type KernelAttachment struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}
type ExecuteStatus string

const (
	ExecuteStatusOK      ExecuteStatus = "ok"
	ExecuteStatusError   ExecuteStatus = "error"
	ExecuteStatusAborted ExecuteStatus = "aborted"
)

type ExecuteResult struct {
	Status           ExecuteStatus      `json:"status"`
	Stdout           string             `json:"stdout"`
	Stderr           string             `json:"stderr"`
	Result           *string            `json:"result,omitempty"`
	DurationMS       *uint64            `json:"durationMs,omitempty"`
	BackgroundOutput *string            `json:"backgroundOutput,omitempty"`
	Error            *KernelErrorInfo   `json:"error,omitempty"`
	Attachments      []KernelAttachment `json:"attachments,omitempty"`
	TimedOutAfterMS  *uint64            `json:"timedOutAfterMs,omitempty"`
	EndedTurn        bool               `json:"endedTurn,omitempty"`
}

func ImageBlocksFromAttachments(a []KernelAttachment) []ToolContentBlock {
	var out []ToolContentBlock
	for _, v := range a {
		for _, m := range ImageMIMETypes {
			if v.MimeType == m {
				out = append(out, ToolContentBlock{Type: "image", Data: v.Data, MimeType: v.MimeType})
				break
			}
		}
	}
	return out
}
func VideoBlocksFromAttachments(a []KernelAttachment) []ToolContentBlock {
	var out []ToolContentBlock
	for _, v := range a {
		for _, m := range VideoMIMETypes {
			if v.MimeType == m {
				out = append(out, ToolContentBlock{Type: "video", Data: v.Data, MimeType: v.MimeType})
				break
			}
		}
	}
	return out
}
func IpythonToolSchema(defaultTimeoutSeconds int) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"type": "object", "required": []string{"code"}, "properties": map[string]any{"code": map[string]any{"type": "string", "description": "Python code to execute in the persistent Python REPL."}, "timeout": map[string]any{"type": "integer", "description": defaultTimeoutSeconds}}})
	return b
}
