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

func TestSessionBindingDoesNotSupersedeDifferentDurableIdentity(t *testing.T) {
	table := newSessionBindingTable()
	file := "/missing/shared.jsonl"
	first := "session-a"
	other := "session-b"
	table.record("worker-a", &first, &file)
	ids, _, ok := table.record("worker-b", &other, &file)
	if ok || len(ids) != 0 {
		t.Fatalf("foreign session superseded binding: %v", ids)
	}
	if got := table.bindingFor("worker-a"); got == nil || got.ActiveSessionID != "worker-a" {
		t.Fatalf("foreign binding rewrote old id: %#v", got)
	}
}
func TestSessionBindingRejectsMissingDurableFile(t *testing.T) {
	table := newSessionBindingTable()
	id := "session"
	if _, _, ok := table.record("worker", &id, nil); ok || table.bindingFor("worker") != nil {
		t.Fatal("in-memory session entered durable table")
	}
}
