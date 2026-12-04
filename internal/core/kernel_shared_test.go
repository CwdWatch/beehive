package core

import (
	"errors"
	"testing"
)

func TestHostRequestHandlersCloneAndMerge(t *testing.T) {
	a := HostRequestHandlers{}
	a.Register("one", func(HostRequestPayload) ([]byte, error) { return []byte("1"), nil })
	clone := a.Clone()
	clone.Register("two", func(HostRequestPayload) ([]byte, error) { return []byte("2"), nil })
	if a.Len() != 1 || clone.Len() != 2 {
		t.Fatalf("copy-on-write lengths: %d %d", a.Len(), clone.Len())
	}
	b := HostRequestHandlers{}
	b.Register("one", func(HostRequestPayload) ([]byte, error) { return []byte("override"), nil })
	a.Merge(b)
	h, ok := a.Get("one")
	if !ok {
		t.Fatal("handler missing")
	}
	got, e := h(HostRequestPayload{})
	if e != nil && !errors.Is(e, errors.Unwrap(e)) {
		_ = got
	}
	if string(got) != "override" {
		t.Fatalf("merged handler=%s", got)
	}
}
