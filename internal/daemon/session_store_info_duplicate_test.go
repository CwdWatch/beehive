package daemon

import "testing"

func TestSessionInfoDuplicateTypedFields(t *testing.T) {
	a := sessionInfoAccumulator{}
	rows := []string{
		`{"type":"session","id":"s","timestamp":"2025-01-01T00:00:00Z","cwd":"/"}`,
		`{"type":"session_info","id":"1","timestamp":"t","name":"first","name":"last"}`,
		`{"type":"message","id":"2","timestamp":"t","message":{"role":"user","role":"assistant","content":"ignored"}}`,
		`{"type":"message","id":"4","timestamp":"t","message":{"role":"assistant","usage":{"input":1,"input":2}}}`,
		`{"type":"message","id":"3","timestamp":"t","message":{"role":"user","content":[{"type":"text","text":"first","text":"last"}]}}`,
	}
	for _, row := range rows {
		if !foldSessionInfoLine(&a, []byte(row)) {
			t.Fatal("failed fold")
		}
	}
	info := finishSessionInfo(a)
	if info.Name != nil || info.MessageCount != 1 || info.FirstMessage != "last" {
		t.Fatalf("unexpected info: %#v", info)
	}
}
