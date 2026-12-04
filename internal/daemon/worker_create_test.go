package daemon

import "testing"

func TestCreatePayloadRLMDepth(t *testing.T) {
	depth, max, err := CreatePayloadRLMDepth([]byte(`{"rlmDepth":2,"rlmMaxDepth":8}`))
	if err != nil || *depth != 2 || *max != 8 {
		t.Fatalf("got %v %v %v", depth, max, err)
	}
	if _, _, err = CreatePayloadRLMDepth([]byte(`{"rlmDepth":-1}`)); err == nil {
		t.Fatal("negative depth accepted")
	}
	if _, _, err = CreatePayloadRLMDepth([]byte(`{"rlmDepth":4294967296}`)); err == nil {
		t.Fatal("overflow depth accepted")
	}
}
