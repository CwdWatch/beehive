package daemon

import (
	"encoding/json"
	"testing"
)

func TestJSONEquivalentBashExecutionPreservesOtherFields(t *testing.T) {
	base := json.RawMessage(`{"role":"bashExecution","exitCode":null,"extra":{"n":1}}`)
	for _, other := range []json.RawMessage{
		json.RawMessage(`{"role":"bashExecution","extra":{"n":2}}`),
		json.RawMessage(`{"role":"bashExecution","extra":{"n":1.0}}`),
		json.RawMessage(`{"role":"bashExecution","extra":{}}`),
		json.RawMessage(`{"role":"bashExecution","exitCode":0,"extra":{"n":1}}`),
	} {
		if jsonEquivalent(base, other) {
			t.Errorf("unexpected equivalence: %s and %s", base, other)
		}
	}
}
