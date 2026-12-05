package types

import (
	"bytes"
	"encoding/json"
	"testing"
)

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
