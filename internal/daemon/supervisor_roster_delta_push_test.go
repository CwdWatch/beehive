package daemon

import (
	"encoding/json"
	"testing"
)

func TestRosterPublicationFiltersChangesAndTracksRemoval(t *testing.T) {
	p := &RosterPublication{}
	a := json.RawMessage(`{"id":"a","activity":"idle"}`)
	if got, _ := p.Filter(map[string]json.RawMessage{"a": a}, nil); len(got) != 1 {
		t.Fatalf("first publication changed rows=%v", got)
	}
	if got, removed := p.Filter(map[string]json.RawMessage{"a": a}, nil); len(got) != 0 || len(removed) != 0 {
		t.Fatalf("identical update was not suppressed: %v %v", got, removed)
	}
	b := json.RawMessage(`{"id":"a","activity":"working"}`)
	if got, _ := p.Filter(map[string]json.RawMessage{"a": b}, nil); len(got) != 1 {
		t.Fatalf("changed row not published: %v", got)
	}
	if got, removed := p.Filter(nil, []string{"a", "missing"}); len(got) != 0 || len(removed) != 1 || removed[0] != "a" {
		t.Fatalf("removal was not filtered: %v %v", got, removed)
	}
}

func TestRosterPublicationRebaseDoesNotSuppressReplayCall(t *testing.T) {
	p := &RosterPublication{}
	row := map[string]json.RawMessage{"a": json.RawMessage(`{"id":"a"}`)}
	p.RebaseAndPublish(row, nil)
	if got, _ := p.Filter(row, nil); len(got) != 0 {
		t.Fatalf("rebase did not update baseline: %v", got)
	}
}

func TestRosterPublicationIgnoresJSONObjectKeyOrder(t *testing.T) {
	p := &RosterPublication{}
	p.Filter(map[string]json.RawMessage{"a": json.RawMessage(`{"id":"a","state":{"activity":"idle","busy":false}}`)}, nil)
	changed, _ := p.Filter(map[string]json.RawMessage{"a": json.RawMessage(`{"state":{"busy":false,"activity":"idle"},"id":"a"}`)}, nil)
	if len(changed) != 0 {
		t.Fatalf("key-order-only rewrite published: %v", changed)
	}
}
