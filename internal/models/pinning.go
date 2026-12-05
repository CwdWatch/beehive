package models

import (
	"fmt"
)

type transportKey struct{ provider, api, baseURL string }
type modelKey struct{ provider, id string }

// PinnedTemplates restrict catalog entries to transports compiled into the client.
type PinnedTemplates struct {
	transports map[transportKey]Model
	exact      map[modelKey]Model
}

func NewPinnedTemplates(models []Model) PinnedTemplates {
	pinned := PinnedTemplates{transports: make(map[transportKey]Model, len(models)), exact: make(map[modelKey]Model, len(models))}
	for _, model := range models {
		if model.Headers != nil {
			headers := make(map[string]string, len(model.Headers))
			for key, value := range model.Headers {
				headers[key] = value
			}
			model.Headers = headers
		}
		pinned.exact[modelKey{model.Provider, model.ID}] = model
		pinned.transports[transportKey{model.Provider, model.Api, model.BaseURL}] = model
	}
	return pinned
}
func PinnedTemplatesFromCompiled() PinnedTemplates { return NewPinnedTemplates(CompiledModels()) }

// PinCatalogModels keeps only records matching a compiled provider/API/base URL tuple.
func PinCatalogModels(catalogModels []Model, templates PinnedTemplates) ([]Model, error) {
	models := make([]Model, 0, len(catalogModels))
	for _, model := range catalogModels {
		key := transportKey{model.Provider, model.Api, model.BaseURL}
		transport, ok := templates.transports[key]
		if !ok {
			continue
		}
		headers := transport.Headers
		if exact, ok := templates.exact[modelKey{model.Provider, model.ID}]; ok && exact.Headers != nil {
			headers = exact.Headers
		}
		if headers != nil {
			copyHeaders := make(map[string]string, len(headers))
			for key, value := range headers {
				copyHeaders[key] = value
			}
			headers = copyHeaders
		}
		model.Headers = headers
		models = append(models, model)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("Catalog has no models supported by this client")
	}
	return models, nil
}
