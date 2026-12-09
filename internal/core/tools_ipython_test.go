package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestFormatExecuteTextIncludesErrorWithoutTraceback(t *testing.T) {
	result := ExecuteResult{Status: ExecuteStatusError, Error: &KernelErrorInfo{Ename: "KernelError", Evalue: "host connection closed"}}
	if got := FormatExecuteText(result, nil, false); got != "KernelError: host connection closed" {
		t.Fatalf("FormatExecuteText() = %q, want kernel error", got)
	}
}

func TestFormatExecuteTextEmptyResultBeforeError(t *testing.T) {
	empty := ""
	result := ExecuteResult{Status: ExecuteStatusError, Result: &empty, Error: &KernelErrorInfo{Traceback: []string{"trace"}}}
	if got := FormatExecuteText(result, nil, false); got != "trace" {
		t.Fatalf("FormatExecuteText() = %q, want trace", got)
	}
}

func TestTimeoutArgMSClampsAndAcceptsJSONNumbers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params map[string]any
		want   *uint64
	}{
		{name: "missing"},
		{name: "five seconds", params: map[string]any{"timeout": float64(5)}, want: uint64PointerForTest(5000)},
		{name: "zero clamps", params: map[string]any{"timeout": 0}, want: uint64PointerForTest(1000)},
		{name: "negative clamps", params: map[string]any{"timeout": -1.5}, want: uint64PointerForTest(1000)},
		{name: "large clamps", params: map[string]any{"timeout": 3600}, want: uint64PointerForTest(180000)},
		{name: "string ignored", params: map[string]any{"timeout": "5"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := TimeoutArgMS(tc.params)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("TimeoutArgMS() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVideoBlocksKeepOnlyVideoAttachments(t *testing.T) {
	attachments := []KernelAttachment{
		{MimeType: "image/png", Data: "image"},
		{MimeType: "video/mp4", Data: "mp4"},
		{MimeType: "audio/wav", Data: "audio"},
		{MimeType: "video/webm", Data: "webm"},
	}
	want := []ToolContentBlock{
		{Type: "video", Data: "mp4", MimeType: "video/mp4"},
		{Type: "video", Data: "webm", MimeType: "video/webm"},
	}
	if got := VideoBlocksFromAttachments(attachments); !reflect.DeepEqual(got, want) {
		t.Fatalf("video blocks = %#v, want %#v", got, want)
	}
}

func TestHumanizePythonTimeout(t *testing.T) {
	for _, tc := range []struct {
		ms   uint64
		want string
	}{{999, "999ms"}, {1000, "1s"}, {1234, "1.234s"}} {
		if got := humanizePythonTimeout(tc.ms); got != tc.want {
			t.Fatalf("humanizePythonTimeout(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
	if got := pythonTimeoutMessage(1000, true); !strings.Contains(got, "kernel was restarted") {
		t.Fatalf("restart timeout message = %q", got)
	}
}

func TestSentAgentMessageJSONMatchesWireShape(t *testing.T) {
	sessionName := "worker"
	role := ReceiverParent
	got := sentAgentMessageJSON(KernelSentAgentMessage{
		ID: "message-1", Message: "hello", DeliveryStatus: SentQueued, ReceiverRole: &role,
		Target: SentAgentMessageTarget{ActiveSessionID: "active-1", SessionID: "session-1", SessionName: &sessionName},
	})
	want := map[string]any{
		"id": "message-1", "message": "hello", "deliveryStatus": "queued", "receiverRole": "parent",
		"target": map[string]any{"activeSessionId": "active-1", "sessionId": "session-1", "sessionName": "worker"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sent message JSON = %#v, want %#v", got, want)
	}
}

type testIpythonExecutor struct {
	result ExecuteResult
}

func (executor testIpythonExecutor) Execute(_ string, options ExecuteOptions) (ExecuteResult, error) {
	if options.OnStream != nil {
		options.OnStream("live output", StreamStdout)
	}
	return executor.result, nil
}

type testIpythonRuntime struct {
	executor    KernelExecutor
	ensureCalls int
	killCalls   int
}

func (runtime *testIpythonRuntime) Ensure(progress KernelBootstrapProgressHandler, _ *AbortSignal) (KernelExecutor, error) {
	runtime.ensureCalls++
	if progress != nil {
		progress("starting kernel")
	}
	return runtime.executor, nil
}

func (runtime *testIpythonRuntime) Kill() {
	runtime.killCalls++
}

func TestExecuteIpythonFailedEndTurnDoesNotTerminate(t *testing.T) {
	runtime := &testIpythonRuntime{executor: testIpythonExecutor{result: ExecuteResult{
		Status: ExecuteStatusError, EndedTurn: true, Error: &KernelErrorInfo{Traceback: []string{"failure"}},
	}}}
	result, err := ExecuteIpython(&IpythonToolOptions{Provisioner: runtime}, "code", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Terminate != nil || !result.IsError {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecuteIpythonRestartsTimedOutAbortedKernel(t *testing.T) {
	limit := uint64(1000)
	runtime := &testIpythonRuntime{executor: testIpythonExecutor{result: ExecuteResult{
		Status: ExecuteStatusAborted, Stdout: "partial", TimedOutAfterMS: &limit,
	}}}
	options := IpythonToolOptions{Provisioner: runtime}
	var updates []ToolUpdate
	result, err := ExecuteIpython(&options, "code", nil, nil, func(update ToolUpdate) {
		updates = append(updates, update)
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.ensureCalls != 1 || runtime.killCalls != 1 {
		t.Fatalf("provisioner calls = ensure %d, kill %d", runtime.ensureCalls, runtime.killCalls)
	}
	if !result.IsError || result.Terminate != nil || len(updates) != 2 {
		t.Fatalf("result/update state = %#v, updates=%d", result, len(updates))
	}
	text, ok := result.Content[0].AsText()
	if !ok || !strings.HasPrefix(text, KernelRestartNotice()) || !strings.Contains(text, "partial") || !strings.Contains(text, "interrupted after 1s") {
		t.Fatalf("model text = %q", text)
	}
	if updates[1].Content[0].Text != "live output" {
		t.Fatalf("stream update = %#v", updates[1])
	}
	var details map[string]any
	if err := json.Unmarshal(result.Details, &details); err != nil {
		t.Fatal(err)
	}
	if details["status"] != "error" || details["kernelRestarted"] != true {
		t.Fatalf("details = %#v", details)
	}
}

type recordingIpythonExecutor struct{ limits *[]*uint64 }

func (executor recordingIpythonExecutor) Execute(_ string, options ExecuteOptions) (ExecuteResult, error) {
	*executor.limits = append(*executor.limits, options.CellTimeoutMS)
	return ExecuteResult{}, nil
}

// A cell without a model timeout must still stop at the session limit; before this, a stuck
// cell (a poll loop on a bash snapshot) ran for 14 minutes.
func TestSessionCellLimitArmsTheDefault(t *testing.T) {
	var limits []*uint64
	kernel := recordingIpythonExecutor{limits: &limits}
	for _, tc := range []struct {
		defaultMS, callMS *uint64
	}{
		{defaultMS: uint64PointerForTest(60_000)},
		{defaultMS: uint64PointerForTest(60_000), callMS: uint64PointerForTest(5_000)},
		{defaultMS: nil, callMS: uint64PointerForTest(5_000)},
		{defaultMS: uint64PointerForTest(0), callMS: uint64PointerForTest(5_000)},
	} {
		if _, err := (sessionCellLimit{kernel: kernel, defaultMS: tc.defaultMS}).Execute("", ExecuteOptions{CellTimeoutMS: tc.callMS}); err != nil {
			t.Fatal(err)
		}
	}
	want := []*uint64{uint64PointerForTest(60_000), uint64PointerForTest(5_000), nil, nil}
	if !reflect.DeepEqual(limits, want) {
		t.Fatalf("limits = %v, want %v", limits, want)
	}
}

func uint64PointerForTest(value uint64) *uint64 { return &value }
