package core

import (
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestRefinementHistoryConcurrentAppend(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harness")
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- AppendGlobalRefinement(dir, RefinementResult{ID: "test"}) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	rows := LoadGlobalRefinementHistory(dir)
	if len(rows) != 16 {
		t.Fatalf("got %d rows, want 16", len(rows))
	}
	scope := HarnessScopeGlobal
	if !reflect.DeepEqual(rows[0], RefinementResult{ID: "test", Scope: &scope}) {
		t.Fatalf("unexpected row: %+v", rows[0])
	}
}
