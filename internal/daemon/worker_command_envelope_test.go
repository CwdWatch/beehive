package daemon

import "testing"

func TestDecodeWorkerCommandHeader(t *testing.T) {
	tests := []struct {
		raw  string
		want workerCommandHeader
	}{
		{`{"commandType":"prompt","requestId":"r"}`, workerCommandHeader{"prompt", "r"}},
		{`{"commandType":42,"requestId":false}`, workerCommandHeader{}},
		{`{"CommandType":"prompt","RequestId":"r"}`, workerCommandHeader{}},
		{`null`, workerCommandHeader{}},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := decodeWorkerCommandHeader([]byte(tt.raw))
			if err != nil || got != tt.want {
				t.Fatalf("got %#v, %v; want %#v", got, err, tt.want)
			}
		})
	}
	if _, err := decodeWorkerCommandHeader([]byte(`{`)); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}
