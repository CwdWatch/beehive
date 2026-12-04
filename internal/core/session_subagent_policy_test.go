package core

import (
	"encoding/json"
	"testing"
)

func TestSessionSubagentPolicyPreservesExplicitEmptyAllowlist(t *testing.T) {
	allowed := []string{}
	raw, err := json.Marshal(SessionSubagentPolicy{AllowedModels: allowed})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"allowedModels":[]}` {
		t.Fatalf("wire: %s", raw)
	}
	var decoded SessionSubagentPolicy
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.AllowedModels == nil || len(decoded.AllowedModels) != 0 {
		t.Fatalf("decoded allowlist: %#v", decoded.AllowedModels)
	}
}
