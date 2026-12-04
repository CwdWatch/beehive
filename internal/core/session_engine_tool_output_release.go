package core

import "encoding/json"

type ReleaseToolOutputsKind uint8

const (
	ReleaseToolOutputsLast ReleaseToolOutputsKind = iota
	ReleaseToolOutputsAll
	ReleaseToolOutputsCurrent
	ReleaseToolOutputsExplicit
	ReleaseToolOutputsExchanges
)

type ReleaseToolOutputs struct {
	Kind      ReleaseToolOutputsKind
	IDs       []string
	Exchanges []json.RawMessage
}

// ParseReleaseToolOutputs validates an agent-requested tool-result projection.
func ParseReleaseToolOutputs(raw json.RawMessage, toolName string, isError bool) *ReleaseToolOutputs {
	if isError || toolName != "python" {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	switch x := v.(type) {
	case string:
		switch x {
		case "last":
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsLast}
		case "all":
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsAll}
		case "current":
			return &ReleaseToolOutputs{Kind: ReleaseToolOutputsCurrent}
		}
	case []any:
		if len(x) == 0 {
			return nil
		}
		ids := make([]string, 0, len(x))
		for _, item := range x {
			s, ok := item.(string)
			if !ok || s == "" {
				return nil
			}
			ids = append(ids, s)
		}
		return &ReleaseToolOutputs{Kind: ReleaseToolOutputsExplicit, IDs: ids}
	case map[string]any:
		records, ok := x["exchanges"].([]any)
		if !ok {
			return nil
		}
		out := make([]json.RawMessage, 0, len(records))
		for _, record := range records {
			b, err := json.Marshal(record)
			if err != nil {
				return nil
			}
			out = append(out, b)
		}
		return &ReleaseToolOutputs{Kind: ReleaseToolOutputsExchanges, Exchanges: out}
	}
	return nil
}
