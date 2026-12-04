package core

import (
	"github.com/csmoke66/beehive/internal/types"
	"sync"
)

type ModelCatalog struct{ Models []types.Model }

var processModelCatalog struct {
	sync.Once
	catalog *ModelCatalog
}

func Catalog() *ModelCatalog {
	processModelCatalog.Do(func() { processModelCatalog.catalog = &ModelCatalog{Models: []types.Model{}} })
	return processModelCatalog.catalog
}
