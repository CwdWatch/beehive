// Package beehive embeds hand-maintained model service catalog assets.
package beehive

import _ "embed"

//go:embed crates/bh-models/catalog/models.json
var ModelCatalogJSON string

//go:embed crates/bh-models/catalog/mcp-services.json
var MCPServiceCatalogJSON string

//go:embed crates/bh-core/src/prompts/layers/model_prompts.json
var ModelPromptsJSON string
