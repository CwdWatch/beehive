package core

import (
	beehive "github.com/csmoke66/beehive"
)

// CompiledPluginsCatalog parses the hand-maintained compiled service catalog.
func CompiledPluginsCatalog() *PluginsCatalog {
	catalog, err := ParsePluginsCatalog([]byte(beehive.MCPServiceCatalogJSON))
	if err != nil {
		panic(err)
	}
	return &catalog
}
