package core

import (
	"sync"

	"github.com/csmoke66/beehive/internal/models"
)

var processModelCatalog struct {
	sync.Once
	catalog *models.ModelCatalog
}

func Catalog() *models.ModelCatalog {
	processModelCatalog.Do(func() {
		catalog := models.DefaultModelCatalog()
		processModelCatalog.catalog = &catalog
	})
	return processModelCatalog.catalog
}
