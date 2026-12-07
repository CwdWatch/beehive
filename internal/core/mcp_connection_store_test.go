package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMcpConnectionApplyVerificationHonorsPendingAttempt(t *testing.T) {
	s := NewInMemoryMcpConnectionStore()
	pending := NewPendingMcpConnectionRecord("conn", "svc", "Example", "https://example.test/mcp")
	attempt := "attempt"
	pending.AttemptID = &attempt
	if ok, e := s.ApplyVerifyResult(pending, true); e != nil || !ok {
		t.Fatalf("initial commit: %v %v", ok, e)
	}
	verified := pending
	verified.AttemptID = nil
	verified.Status = McpConnectionConnected
	if ok, e := s.ApplyVerifyResult(verified, true); e != nil || ok {
		t.Fatalf("verification should not replace a pending attempt: %v %v", ok, e)
	}
	if got, _ := s.Get("conn"); got.AttemptID == nil || *got.AttemptID != "attempt" {
		t.Fatalf("record=%+v", got)
	}
}

func TestMcpConnectionStoreRejectsMalformedFileBeforeFiltering(t *testing.T) {
	const valid = `"good":{"connectionId":"good","serviceId":"svc","endpoint":"https://example.test/mcp","label":"Example","status":"pending","createdAt":1,"updatedAt":1}`
	cases := []struct {
		name, document string
		want           int
	}{
		{"valid", `{"version":1,"connections":{` + valid + `}}`, 1},
		{"filtered mismatch", `{"version":1,"connections":{` + valid + `,"other":{"connectionId":"different","serviceId":"svc","endpoint":"e","label":"l","status":"pending","createdAt":1,"updatedAt":1}}}`, 1},
		{"unknown file field", `{"version":1,"extra":true,"connections":{` + valid + `}}`, 0},
		{"invalid status", `{"version":1,"connections":{` + valid + `,"bad":{"connectionId":"bad","serviceId":"svc","endpoint":"e","label":"l","status":"unknown","createdAt":1,"updatedAt":1}}}`, 0},
		{"missing status", `{"version":1,"connections":{` + valid + `,"bad":{"connectionId":"bad","serviceId":"svc","endpoint":"e","label":"l","createdAt":1,"updatedAt":1}}}`, 0},
		{"negative tool count", `{"version":1,"connections":{` + valid + `,"bad":{"connectionId":"bad","serviceId":"svc","endpoint":"e","label":"l","status":"pending","createdAt":1,"updatedAt":1,"toolCount":-1}}}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "connections.json")
			if err := os.WriteFile(path, []byte(tc.document), 0600); err != nil {
				t.Fatal(err)
			}
			store := NewMcpConnectionStore(path)
			if got := len(store.Records()); got != tc.want {
				t.Fatalf("load: got %d records, want %d", got, tc.want)
			}
			if err := store.Remove("absent"); err != nil {
				t.Fatal(err)
			}
			if got := len(NewMcpConnectionStore(path).Records()); got != tc.want {
				t.Fatalf("mutation: got %d records, want %d", got, tc.want)
			}
		})
	}
}

func TestMcpConnectionStoreIgnoresCaseVariantRecordFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connections.json")
	document := `{"version":1,"connections":{"c1":{"connectionId":"c1","serviceId":"svc","endpoint":"https://example.test/mcp","label":"Example","Label":"Other","status":"pending","createdAt":1,"updatedAt":2}}}`
	if err := os.WriteFile(path, []byte(document), 0600); err != nil {
		t.Fatal(err)
	}
	record, ok := NewMcpConnectionStore(path).Get("c1")
	if !ok || record.Label != "Example" {
		t.Fatalf("record=%+v ok=%v", record, ok)
	}
}

func TestMcpConnectionStorePersistsValidatedRecords(t *testing.T) {
	path := t.TempDir() + "/mcp-connections.json"
	s := NewMcpConnectionStore(path)
	record := NewPendingMcpConnectionRecord("c1", "svc", "Example", "https://example.test/mcp")
	if ok, err := s.ApplyVerifyResult(record, true); err != nil || !ok {
		t.Fatalf("upsert: %v %v", ok, err)
	}
	reopened := NewMcpConnectionStore(path)
	got, ok := reopened.Get("c1")
	if !ok || got != record {
		t.Fatalf("reloaded record=%+v ok=%v", got, ok)
	}
}

func TestMcpConnectionStoreWritesSerdeCompatibleText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connections.json")
	store := NewMcpConnectionStore(path)
	record := McpConnectionRecord{ConnectionID: "c1", ServiceID: "svc", Endpoint: "https://example.test/mcp?a=1&b=2", Label: "<Example>", Status: McpConnectionPending, CreatedAt: 1, UpdatedAt: 2}
	if ok, err := store.ApplyVerifyResult(record, true); err != nil || !ok {
		t.Fatalf("upsert: %v %v", ok, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "version": 1,
  "connections": {
    "c1": {
      "connectionId": "c1",
      "serviceId": "svc",
      "endpoint": "https://example.test/mcp?a=1&b=2",
      "label": "<Example>",
      "status": "pending",
      "createdAt": 1,
      "updatedAt": 2
    }
  }
}`
	if string(got) != want {
		t.Fatalf("disk bytes:\n%s\nwant:\n%s", got, want)
	}
}
