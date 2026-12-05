package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

type goldenReplayCorpus struct {
	CaseCount int               `json:"caseCount"`
	Cases     []json.RawMessage `json:"cases"`
}

func readGoldenReplayCorpus(t *testing.T, name string) goldenReplayCorpus {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate golden replay test source")
	}
	repo := filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))
	path := filepath.Join(repo, "crates", "bh-core", "tests", "golden", "corpus", name+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read corpus %s: %v", path, err)
	}
	var corpus goldenReplayCorpus
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("decode corpus %s: %v", path, err)
	}
	if len(corpus.Cases) != corpus.CaseCount {
		t.Fatalf("corpus %s has %d cases, expected %d", name, len(corpus.Cases), corpus.CaseCount)
	}
	return corpus
}

func assertGoldenJSONEqual(t *testing.T, actual any, expected json.RawMessage, what string) {
	t.Helper()
	actualJSON, err := json.Marshal(actual)
	if err != nil {
		t.Fatalf("marshal %s: %v", what, err)
	}
	var got, want any
	if err := json.Unmarshal(actualJSON, &got); err != nil {
		t.Fatalf("decode actual %s: %v", what, err)
	}
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatalf("decode expected %s: %v", what, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s mismatch\nexpected: %s\n  actual: %s", what, expected, actualJSON)
	}
}

type goldenIpythonResult struct {
	OK         bool   `json:"ok"`
	IsError    bool   `json:"isError"`
	OutputText string `json:"outputText"`
	Error      string `json:"error"`
}

type goldenProvisionerCalls struct {
	Ensure  int `json:"ensure"`
	Execute int `json:"execute"`
	Kill    int `json:"kill"`
}

type goldenIpythonCase struct {
	Name             string                 `json:"name"`
	Code             string                 `json:"code"`
	MockResults      []json.RawMessage      `json:"mockResults"`
	Result           goldenIpythonResult    `json:"result"`
	ProvisionerCalls goldenProvisionerCalls `json:"provisionerCalls"`
}

type goldenExecution struct {
	Status           string            `json:"status"`
	Stdout           string            `json:"stdout"`
	Stderr           string            `json:"stderr"`
	Result           *string           `json:"result"`
	DurationMS       *uint64           `json:"durationMs"`
	BackgroundOutput *string           `json:"backgroundOutput"`
	Error            json.RawMessage   `json:"error"`
	SentMessages     []json.RawMessage `json:"sentAgentMessages"`
}

func goldenMockExecution(t *testing.T, raw json.RawMessage) ExecuteResult {
	t.Helper()
	var entry goldenExecution
	if err := json.Unmarshal(raw, &entry); err != nil {
		t.Fatalf("decode mock execution: %v", err)
	}
	result := ExecuteResult{
		Status:           ExecuteStatusOK,
		Stdout:           entry.Stdout,
		Stderr:           entry.Stderr,
		Result:           entry.Result,
		DurationMS:       entry.DurationMS,
		BackgroundOutput: entry.BackgroundOutput,
	}
	switch entry.Status {
	case "", "ok":
	case "error":
		result.Status = ExecuteStatusError
	case "aborted":
		result.Status = ExecuteStatusAborted
	default:
		t.Fatalf("unknown mock execution status %q", entry.Status)
	}
	if len(entry.Error) != 0 {
		var value struct {
			Ename     string   `json:"ename"`
			Evalue    string   `json:"evalue"`
			Traceback []string `json:"traceback"`
		}
		if err := json.Unmarshal(entry.Error, &value); err != nil {
			t.Fatalf("decode mock execution error: %v", err)
		}
		result.Error = &KernelErrorInfo{Ename: value.Ename, Evalue: value.Evalue, Traceback: value.Traceback}
	}
	for _, message := range entry.SentMessages {
		if parsed, ok := ParseSentAgentMessage(message); ok {
			result.SentAgentMessages = append(result.SentAgentMessages, *parsed)
		}
	}
	return result
}

type goldenKernel struct {
	executions []ExecuteResult
	execCalls  int
	nextIndex  int
}

func (kernel *goldenKernel) Execute(_ string, _ ExecuteOptions) (ExecuteResult, error) {
	kernel.execCalls++
	if len(kernel.executions) == 0 {
		return ExecuteResult{Status: ExecuteStatusOK}, nil
	}
	index := kernel.nextIndex
	if index >= len(kernel.executions) {
		index = len(kernel.executions) - 1
	}
	kernel.nextIndex++
	return kernel.executions[index], nil
}

type goldenProvisioner struct {
	kernel      *goldenKernel
	ensureCalls int
	killCalls   int
}

func (provisioner *goldenProvisioner) Ensure(KernelBootstrapProgressHandler, *AbortSignal) (KernelExecutor, error) {
	provisioner.ensureCalls++
	return provisioner.kernel, nil
}

func (provisioner *goldenProvisioner) Kill() {
	provisioner.killCalls++
}

func TestGoldenIpythonGroupMatchesTS(t *testing.T) {
	corpus := readGoldenReplayCorpus(t, "ipython")
	for _, rawCase := range corpus.Cases {
		var testCase goldenIpythonCase
		if err := json.Unmarshal(rawCase, &testCase); err != nil {
			t.Fatalf("decode case: %v", err)
		}
		t.Run(testCase.Name, func(t *testing.T) {
			executions := make([]ExecuteResult, 0, len(testCase.MockResults))
			for _, raw := range testCase.MockResults {
				executions = append(executions, goldenMockExecution(t, raw))
			}
			kernel := &goldenKernel{executions: executions}
			provisioner := &goldenProvisioner{kernel: kernel}
			options := IpythonToolOptions{Provisioner: provisioner}
			result, err := ExecuteIpython(&options, testCase.Code, nil, nil, nil, nil)
			if err != nil {
				got := goldenIpythonResult{Error: err.Error()}
				if got != testCase.Result {
					t.Fatalf("result = %#v, want %#v", got, testCase.Result)
				}
			} else {
				if len(result.Content) == 0 {
					t.Fatal("tool result has no content")
				}
				text, ok := result.Content[0].AsText()
				if !ok {
					t.Fatal("first result block is not text")
				}
				got := goldenIpythonResult{OK: true, IsError: result.IsError, OutputText: text}
				if got != testCase.Result {
					t.Fatalf("result = %#v, want %#v", got, testCase.Result)
				}
			}
			calls := goldenProvisionerCalls{Ensure: provisioner.ensureCalls, Execute: kernel.execCalls, Kill: provisioner.killCalls}
			if calls != testCase.ProvisionerCalls {
				t.Fatalf("provisioner calls = %#v, want %#v", calls, testCase.ProvisionerCalls)
			}
		})
	}
}

func TestIpythonDetailsCarryCellEditDiffs(t *testing.T) {
	line := uint64(10)
	kernel := &goldenKernel{executions: []ExecuteResult{{
		Status: ExecuteStatusOK,
		Diffs: []KernelDiffDisplay{
			{Path: "src/app.py", OldStr: "x = 1", NewStr: "x = 2", StartLine: &line},
			{Path: "src/app.py", OldStr: "x = 1", NewStr: "x = 2"},
		},
	}}}
	options := IpythonToolOptions{Provisioner: &goldenProvisioner{kernel: kernel}}
	result, err := ExecuteIpython(&options, "edit()", nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var details map[string]json.RawMessage
	if err := json.Unmarshal(result.Details, &details); err != nil {
		t.Fatal(err)
	}
	assertGoldenJSONEqual(t, details["diffs"], json.RawMessage(`[
		{"path":"src/app.py","diff":"-10 x = 1\n+10 x = 2"},
		{"path":"src/app.py","diff":"-1 x = 1\n+1 x = 2"}
	]`), "ipython diff details")
}

type goldenSchemaCase struct {
	Tool          string `json:"tool"`
	ExecutionMode string `json:"executionMode"`
}

func TestGoldenSchemaGroupMatchesTS(t *testing.T) {
	corpus := readGoldenReplayCorpus(t, "schema")
	for _, rawCase := range corpus.Cases {
		var testCase goldenSchemaCase
		if err := json.Unmarshal(rawCase, &testCase); err != nil {
			t.Fatalf("decode schema case: %v", err)
		}
		t.Run(testCase.Tool, func(t *testing.T) {
			definition := CreateIpythonToolDefinition("/tmp", IpythonToolOptions{
				Provisioner: &goldenProvisioner{kernel: &goldenKernel{}},
			})
			actual := map[string]any{
				"tool":          testCase.Tool,
				"name":          definition.Name,
				"label":         definition.Label,
				"description":   definition.Description,
				"promptSnippet": definition.PromptSnippet,
				"executionMode": string(*definition.ExecutionMode),
				"parameters":    definition.Parameters,
			}
			assertGoldenJSONEqual(t, actual, rawCase, "schema/"+testCase.Tool)
		})
	}
}
