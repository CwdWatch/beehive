package types

import "encoding/json"

func (c ModelCompat) MarshalJSON() ([]byte, error)  { return json.Marshal(c.Raw) }
func (c *ModelCompat) UnmarshalJSON(b []byte) error { return json.Unmarshal(b, &c.Raw) }

func (v *MaxTokensField) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "max_completion_tokens", "max_tokens")
	*v = MaxTokensField(value)
	return err
}
func (v MaxTokensField) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "max_completion_tokens", "max_tokens")
}
func (v *ThinkingFormat) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "openai", "openrouter", "deepseek", "zai", "qwen", "qwen-chat-template")
	*v = ThinkingFormat(value)
	return err
}
func (v ThinkingFormat) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "openai", "openrouter", "deepseek", "zai", "qwen", "qwen-chat-template")
}
func (v *CacheControlFormat) UnmarshalJSON(raw []byte) error {
	value, err := decodeWireEnum(raw, "anthropic")
	*v = CacheControlFormat(value)
	return err
}
func (v CacheControlFormat) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "anthropic")
}
