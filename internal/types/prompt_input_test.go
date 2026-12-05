package types

import (
	"encoding/json"
	"testing"
)

func TestPromptInputPreservesOptionalPayloads(t *testing.T) {
	in := []byte(`{"content":"hello","streamingBehavior":"followUp","queueIfBusy":false,"admissionId":"a","prefixMessages":[{"role":"user"}]}`)
	var input PromptInput
	if err := json.Unmarshal(in, &input); err != nil {
		t.Fatal(err)
	}
	if input.StreamingBehavior == nil || *input.StreamingBehavior != StreamingBehaviorFollowUp || input.QueueIfBusy == nil || *input.QueueIfBusy {
		t.Fatalf("input=%+v", input)
	}
	out, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("fields=%v", got)
	}
}
