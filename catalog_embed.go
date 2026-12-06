// Package beehive embeds hand-maintained model service catalog assets.
package beehive

import _ "embed"

//go:embed catalog/models.json
var ModelCatalogJSON string

//go:embed catalog/mcp-services.json
var MCPServiceCatalogJSON string

//go:embed catalog/model_prompts.json
var ModelPromptsJSON string
