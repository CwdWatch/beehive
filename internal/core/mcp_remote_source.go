package core

// CompiledPluginsCatalog returns the compiled-in service catalog, or nil when unavailable.
func CompiledPluginsCatalog() *PluginsCatalog { return ParsePluginsCatalog(McpServiceCatalogBytes) }
