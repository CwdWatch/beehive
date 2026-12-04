package core

import "testing"

func TestMcpConnectionApplyVerificationHonorsPendingAttempt(t *testing.T) {
	s := NewInMemoryMcpConnectionStore()
	pending := NewPendingMcpConnectionRecord("conn", "svc", "https://example.test/mcp", "Example", "attempt")
	if ok, e := s.ApplyVerifyResult(pending, true); e != nil || !ok {
		t.Fatalf("initial commit: %v %v", ok, e)
	}
	verified := pending
	verified.AttemptID = nil
	verified.Status = McpConnectionConnected
	if ok, e := s.ApplyVerifyResult(verified, true); e != nil || !ok {
		t.Fatalf("verification: %v %v", ok, e)
	}
	newer := pending
	newer.AttemptID = ptrStringForTest("newer")
	if ok, e := s.ApplyVerifyResult(verified, true); e != nil || ok {
		t.Fatalf("stale verification overwrote pending attempt: %v %v", ok, e)
	}
	if got, _ := s.Get("conn"); got.AttemptID == nil || *got.AttemptID != "newer" {
		t.Fatalf("record=%+v", got)
	}
}
func ptrStringForTest(s string) *string { return &s }
