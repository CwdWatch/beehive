package types

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestWorkerDescriptorFieldsUseExactCase(t *testing.T) {
	in := []byte(`{"version":2,"workerId":"w","pid":9,"socketPath":"/w","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"SessionPath":42},"consecutiveFailures":0,"LastError":42}`)
	var got DaemonWorkerDescriptor
	if err := json.Unmarshal(in, &got); err != nil {
		t.Fatal(err)
	}
	if got.LastError != nil || got.CreateCommand.SessionPath != nil || string(got.Rest["LastError"]) != "42" || string(got.CreateCommand.Rest["SessionPath"]) != "42" {
		t.Fatalf("case-mismatched fields were not preserved as extensions: %+v", got)
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var before, after map[string]any
	if err := json.Unmarshal(in, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out, &after); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("round trip: %s", out)
	}
}

func TestDaemonWorkerDescriptorTypedRoundTrip(t *testing.T) {
	in := []byte(`{"version":2,"workerId":"w","pid":9,"socketPath":"/w.sock","recoveryJournalPath":"/j","supervisorSocketPath":"/s","authenticationToken":"t","rootActiveSessionId":"a","createdAt":"c","updatedAt":"u","lifecycle":"ready","createCommand":{"sessionPath":"/p","future":1},"consecutiveFailures":0,"future":true}`)
	var got DaemonWorkerDescriptor
	if err := json.Unmarshal(in, &got); err != nil {
		t.Fatal(err)
	}
	if got.WorkerID != "w" || got.CreateCommand.SessionPath == nil || *got.CreateCommand.SessionPath != "/p" {
		t.Fatalf("decoded fields: %+v", got)
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if json.Unmarshal(in, &a) != nil || json.Unmarshal(out, &b) != nil {
		t.Fatal("invalid round-trip json")
	}
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if !bytes.Equal(ab, bb) {
		t.Fatalf("round trip lost fields: %s", out)
	}
	invalid := bytes.Replace(in, []byte(`"workerId":"w"`), []byte(`"workerId":null`), 1)
	if err := json.Unmarshal(invalid, &DaemonWorkerDescriptor{}); err == nil {
		t.Fatal("accepted null required string")
	}
}

func TestDaemonResponseOmitsNullData(t *testing.T) {
	var response DaemonResponse
	if err := json.Unmarshal([]byte(`{"command":"get_state","success":true,"data":null}`), &response); err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"command":"get_state","success":true}` {
		t.Fatalf("got %s", got)
	}
}
