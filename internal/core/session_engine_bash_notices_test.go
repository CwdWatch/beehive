package core

import (
	"encoding/json"
	"testing"
)

func TestBashNoticeValidationMatchesPayloadContract(t *testing.T) {
	notice, err := validateBashCompletion(json.RawMessage(`{"pid":17,"command":"pwd","exitCode":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if notice.Row.CustomType != ASYNC_BASH_COMPLETION_CUSTOM_TYPE || notice.Row.Content.Text != "[bash-done pid:17 exit:1]\n\nCommand: \"pwd\"" {
		t.Fatalf("completion notice = %#v", notice)
	}
	if got := string(notice.Row.Details); got != `{"pid":17,"command":"pwd","exitCode":1}` {
		t.Fatalf("completion details = %s", got)
	}
	for _, payload := range []string{
		`{"pid":0,"command":"pwd","exitCode":1}`,
		`{"pid":17,"command":"","exitCode":1}`,
		`{"pid":17,"command":"pwd","exitCode":"1"}`,
	} {
		if _, err := validateBashCompletion(json.RawMessage(payload)); err == nil {
			t.Fatalf("accepted invalid completion payload %s", payload)
		}
	}
}

func TestFactoryProgressValidationSanitizesHeadersAndPreservesDetails(t *testing.T) {
	notice, err := validateFactoryProgress(json.RawMessage(`{"run_id":"run\nid","kind":"build","node":"node\n1","detail":"step\n2"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := notice.Row.Content.Text, "[factory-progress run: run id kind: build detail: step 2 node: node 1]"; got != want {
		t.Fatalf("content = %q, want %q", got, want)
	}
	if got, want := string(notice.Row.Details), `{"runId":"run\nid","kind":"build","detail":"step\n2","node":"node\n1"}`; got != want {
		t.Fatalf("details = %s, want %s", got, want)
	}
}
