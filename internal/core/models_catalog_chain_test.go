package core

import "testing"

func TestCatalogReturnsProcessSharedModelCatalog(t *testing.T) {
	if Catalog() != Catalog() {
		t.Fatal("Catalog returned different process-level instances")
	}
}
