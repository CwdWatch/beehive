package telemetry

import "encoding/json"

type Properties map[string]any

func NewProperties() Properties { return Properties{} }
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
	switch v.(type) {
	case nil, string, bool, float32, float64, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return true
	}
	return false
}
