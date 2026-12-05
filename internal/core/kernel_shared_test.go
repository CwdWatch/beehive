package core

import (
	"encoding/json"
	"testing"
)

func TestHostRequestHandlersCloneAndMerge(t *testing.T) {
	a := HostRequestHandlers{}
	a.Register("one", func(HostRequestPayload) (json.RawMessage, error) { return json.RawMessage("1"), nil })
	clone := a.Clone()
	clone.Register("two", func(HostRequestPayload) (json.RawMessage, error) { return json.RawMessage("2"), nil })
	if a.Len() != 1 || clone.Len() != 2 {
		t.Fatalf("copy-on-write lengths: %d %d", a.Len(), clone.Len())
	}
	b := HostRequestHandlers{}
	b.Register("one", func(HostRequestPayload) (json.RawMessage, error) { return json.RawMessage("override"), nil })
	a.Merge(b)
	h, ok := a.Get("one")
	if !ok {
		t.Fatal("handler missing")
	}
	got, e := h(HostRequestPayload{})
	if e != nil {
		t.Fatal(e)
	}
	if string(got) != "override" {
		t.Fatalf("merged handler=%s", got)
	}
}

func TestParseAttachmentDisplayRejectsNullStrings(t *testing.T) {
	for _, payload := range []string{
		`{"mime_type":null,"data":"abc"}`,
		`{"mime_type":"image/png","data":null}`,
	} {
		attachment, oversized := ParseAttachmentDisplay(json.RawMessage(payload))
		if attachment != nil || oversized != nil {
			t.Errorf("ParseAttachmentDisplay(%s) = %#v, %#v; want nil, nil", payload, attachment, oversized)
		}
	}
	attachment, oversized := ParseAttachmentDisplay(json.RawMessage(`{"mime_type":"image/png","data":"abc","path":null}`))
	if oversized != nil || attachment == nil || attachment.Path != nil {
		t.Fatalf("null path: attachment=%#v oversized=%#v", attachment, oversized)
	}
}
