package core

import (
	"encoding/json"
	"fmt"
	"strings"
)

var ImageMIMETypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}
var VideoMIMETypes = []string{"video/mp4", "video/webm"}

type KernelErrorInfo struct {
	Ename     string   `json:"ename"`
	Evalue    string   `json:"evalue"`
	Traceback []string `json:"traceback"`
}
type KernelAttachment struct {
	MimeType string  `json:"mimeType"`
	Data     string  `json:"data"`
	Path     *string `json:"path,omitempty"`
}
type ExecuteStatus string

const (
	ExecuteStatusOK      ExecuteStatus = "ok"
	ExecuteStatusError   ExecuteStatus = "error"
	ExecuteStatusAborted ExecuteStatus = "aborted"
)

type ExecuteResult struct {
	Status             ExecuteStatus            `json:"status"`
	Stdout             string                   `json:"stdout"`
	Stderr             string                   `json:"stderr"`
	Result             *string                  `json:"result,omitempty"`
	Diffs              []KernelDiffDisplay      `json:"diffs,omitempty"`
	Attachments        []KernelAttachment       `json:"attachments,omitempty"`
	SentAgentMessages  []KernelSentAgentMessage `json:"sentAgentMessages,omitempty"`
	BashCommands       *KernelBashCommands      `json:"bashCommands,omitempty"`
	TranscriptReads    []json.RawMessage        `json:"transcriptReads,omitempty"`
	ReleaseToolOutputs json.RawMessage          `json:"releaseToolOutputs,omitempty"`
	ContextNote        *string                  `json:"contextNote,omitempty"`
	BackgroundOutput   *string                  `json:"backgroundOutput,omitempty"`
	EndedTurn          bool                     `json:"endedTurn,omitempty"`
	Error              *KernelErrorInfo         `json:"error,omitempty"`
	DurationMS         *uint64                  `json:"durationMs,omitempty"`
	TimedOutAfterMS    *uint64                  `json:"timedOutAfterMs,omitempty"`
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

const PythonReplTimeoutMaxSeconds uint64 = 180

const IpythonToolDescription = "Execute Python code in a persistent Python REPL. Top-level `await` is supported. Variables, imports, and loaded data persist across calls, and are revived on a best-effort basis when a session is resumed (objects that cannot be serialized are dropped and reported). Run shell commands with `bash('cmd')` / `await bash('cmd')`. Project imports, tests, scripts, CLIs, and dependency checks should run through the target project's own environment."

// TimeoutArgMS reads the model's timeout in seconds, truncating and clamping it to 1..=180.
func TimeoutArgMS(params map[string]any) *uint64 {
	value, ok := params["timeout"].(float64)
	if !ok {
		return nil
	}
	seconds := uint64(value)
	if seconds < 1 {
		seconds = 1
	}
	if seconds > PythonReplTimeoutMaxSeconds {
		seconds = PythonReplTimeoutMaxSeconds
	}
	ms := seconds * 1000
	return &ms
}

func humanizePythonTimeout(ms uint64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms%1000 == 0 {
		return fmt.Sprintf("%ds", ms/1000)
	}
	return fmt.Sprintf("%d.%03ds", ms/1000, ms%1000)
}

func pythonTimeoutMessage(ms uint64, restarted bool) string {
	message := fmt.Sprintf("This cell was interrupted after %s: long blocking work stops the session. Make it non-blocking: start the work as a task (`task = asyncio.create_task(...)`; wrap blocking libraries with `asyncio.to_thread`) and check `task.done()` / `task.result()` in later cells. Run shell commands with `bash()`. A cell that legitimately needs longer can pass a larger `timeout` (max 180 s), but long work belongs in tasks.", humanizePythonTimeout(ms))
	if restarted {
		message += " The cell did not stop on the interrupt, so the kernel was restarted."
	}
	return message
}

// FormatExecuteText composes the model-visible text for a kernel result.
func FormatExecuteText(result ExecuteResult, backgroundOutput *string, kernelRestarted bool) string {
	parts := make([]string, 0, 5)
	if result.Stdout != "" {
		parts = append(parts, result.Stdout)
	}
	if result.Stderr != "" {
		parts = append(parts, result.Stderr)
	}
	if result.Result != nil {
		parts = append(parts, *result.Result)
	}
	if result.TimedOutAfterMS != nil {
		parts = append(parts, pythonTimeoutMessage(*result.TimedOutAfterMS, kernelRestarted))
	} else if result.Status == ExecuteStatusError && result.Error != nil {
		parts = append(parts, strings.Join(result.Error.Traceback, "\n"))
	}
	text := strings.Join(parts, "\n")
	if backgroundOutput != nil {
		prefix := ""
		if text != "" {
			prefix = "\n"
		}
		text += prefix + "[background output (unattributed)]\n" + *backgroundOutput
	}
	return text
}

func IpythonToolSchema(defaultTimeoutSeconds int) json.RawMessage {
	codeDescription := "Python code to execute in the persistent Python REPL. Use the target project's own environment for project imports, tests, scripts, CLIs, and dependency checks instead of direct kernel imports."
	timeoutDescription := fmt.Sprintf("Seconds before this cell is interrupted (default %d unless the user configured otherwise, max %d).", defaultTimeoutSeconds, PythonReplTimeoutMaxSeconds)
	b, _ := json.Marshal(map[string]any{"type": "object", "required": []string{"code"}, "properties": map[string]any{"code": map[string]any{"type": "string", "description": codeDescription}, "timeout": map[string]any{"type": "integer", "description": timeoutDescription}}})
	return b
}
