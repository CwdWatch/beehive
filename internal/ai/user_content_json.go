package ai

import (
	"bytes"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

func opaqueUserContentText(raw []byte) string {
	if !json.Valid(raw) || types.ValidateSerdeJSONNumbers(raw) != nil {
		return string(raw)
	}
	encoded, err := types.NormalizeSerdeJSONValue(bytes.TrimSpace(raw))
	if err != nil {
		return string(raw)
	}
	return string(types.LiteralSerdeJSONEscapes(encoded))
}
