package daemon

import "testing"

func TestReplayLedgerSpawnRenameDelete(t *testing.T) {
	data := []byte("{\"v\":1,\"at\":\"now\",\"op\":\"spawn\",\"childId\":\"c\",\"parent\":\"p\",\"child\":\"/s/c.jsonl\",\"depth\":1,\"name\":\"old\"}\n{\"v\":1,\"at\":\"now\",\"op\":\"rename\",\"childId\":\"c\",\"child\":\"/s/c.jsonl\",\"name\":\"new\"}\n{\"v\":1,\"at\":\"now\",\"op\":\"delete\",\"childId\":\"c\",\"child\":\"/s/c.jsonl\",\"reason\":\"user\"}\n")
	edges, errs := ReplayLedger(data)
	if len(errs) != 0 || len(edges) != 1 || edges[0].Name != "new" || !edges[0].Deleted {
		t.Fatalf("unexpected replay: %#v, %v", edges, errs)
	}
}

func TestReplayLedgerAcceptsEmptyStringFields(t *testing.T) {
	data := []byte(`{"v":1,"at":"","op":"spawn","childId":"","parent":"","child":"","depth":1,"name":""}
{"v":1,"at":"","op":"rename","childId":"","child":"","name":"renamed"}
{"v":1,"at":"","op":"delete","childId":"","child":"","reason":"user"}`)
	edges, errs := ReplayLedger(data)
	if len(errs) != 0 || len(edges) != 1 || edges[0].Name != "renamed" || !edges[0].Deleted {
		t.Fatalf("unexpected replay: %#v, %v", edges, errs)
	}
}
