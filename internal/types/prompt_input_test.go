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

func TestPromptInputTreatsNullOptionsAsAbsent(t *testing.T) {
	var input PromptInput
	if err := json.Unmarshal([]byte(`{"content":null,"images":null,"source":null,"customMessage":null,"prefixMessages":null,"queueIfBusy":false}`), &input); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"queueIfBusy":false}` {
		t.Fatalf("serialized prompt input = %s", out)
	}
	if err := json.Unmarshal([]byte(`null`), &input); err == nil {
		t.Fatal("accepted null prompt input")
	}
}
