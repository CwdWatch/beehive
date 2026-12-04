package core

import "testing"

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
