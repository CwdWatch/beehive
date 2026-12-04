package daemon

import "testing"

func TestSessionBindingSupersede(t *testing.T) {
	table := newSessionBindingTable()
	id, file := "session", "/missing/session.jsonl"
	if _, _, ok := table.record("worker1", &id, &file); ok {
		t.Fatal("first bind superseded")
	}
	ids, b, ok := table.record("worker2", &id, &file)
	if !ok || len(ids) != 1 || ids[0] != "worker1" || b.ActiveSessionID != "worker2" {
		t.Fatalf("supersede = %v, %#v, %v", ids, b, ok)
	}
	if got := table.bindingFor("worker1"); got == nil || got.ActiveSessionID != "worker2" {
		t.Fatalf("old id not redirected: %#v", got)
	}
	table.forgetFile(file)
	if table.bindingFor("worker1") != nil {
		t.Fatal("forgotten binding remains")
	}
}
