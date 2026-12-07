package telemetry

import (
	"encoding/json"
	"math"
	"strings"
)

type Properties map[string]any

func NewProperties() Properties { return Properties{} }

func (p Properties) object() Properties {
	if p == nil {
		return NewProperties()
	}
	return p
}
func (p Properties) Set(key string, value any) {
	if isPrimitive(value) {
		p[key] = value
	}
}
func (p Properties) Merge(other Properties) {
	for key, value := range other {
		if isPrimitive(value) {
			p[key] = cloneProperty(value)
			continue
		}
		if nested, ok := value.(Properties); ok {
			p[key] = cloneProperties(nested)
		}
	}
}
func (p Properties) SetMap(key string, value Properties) {
	p[key] = cloneProperties(value)
}
func (p Properties) Get(key string) (any, bool) { v, ok := p[key]; return v, ok }
func (p Properties) Len() int                   { return len(p) }
func (p Properties) IsEmpty() bool              { return len(p) == 0 }
func isPrimitive(v any) bool {
	switch value := v.(type) {
	case nil, string, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case float32:
		number := float64(value)
		return !math.IsNaN(number) && !math.IsInf(number, 0)
	case float64:
		return !math.IsNaN(value) && !math.IsInf(value, 0)
	case json.Number:
		text := value.String()
		return text != "" && strings.TrimSpace(text) == text && json.Valid([]byte(text)) && (text[0] == '-' || text[0] >= '0' && text[0] <= '9')
	default:
		return false
	}
}
