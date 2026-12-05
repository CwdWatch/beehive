package types

import (
	"encoding/json"
	"fmt"
)

func decodeWireEnum(raw []byte, values ...string) (string, error) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return validateWireEnum(value, values...)
}
func validateWireEnum(value string, values ...string) (string, error) {
	for _, allowed := range values {
		if value == allowed {
			return value, nil
		}
	}
	return "", fmt.Errorf("invalid AI enum value %q", value)
}
func encodeWireEnum(value string, values ...string) ([]byte, error) {
	for _, allowed := range values {
		if value == allowed {
			return json.Marshal(value)
		}
	}
	return nil, fmt.Errorf("invalid AI enum value %q", value)
}
func (v *KnownApi) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, string(KnownApiOpenaiCompletions), string(KnownApiMistralConversations), string(KnownApiOpenaiResponses), string(KnownApiAzureOpenaiResponses), string(KnownApiOpenaiCodexResponses), string(KnownApiAnthropicMessages), string(KnownApiBedrockConverseStream), string(KnownApiGoogleGenerativeAi), string(KnownApiGoogleVertex))
	*v = KnownApi(x)
	return e
}
func (v KnownApi) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), string(KnownApiOpenaiCompletions), string(KnownApiMistralConversations), string(KnownApiOpenaiResponses), string(KnownApiAzureOpenaiResponses), string(KnownApiOpenaiCodexResponses), string(KnownApiAnthropicMessages), string(KnownApiBedrockConverseStream), string(KnownApiGoogleGenerativeAi), string(KnownApiGoogleVertex))
}
func (v *KnownProvider) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, providerEnumValues()...)
	*v = KnownProvider(x)
	return e
}
func (v KnownProvider) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), providerEnumValues()...)
}
func providerEnumValues() []string {
	return []string{string(KnownProviderAmazonBedrock), string(KnownProviderAnthropic), string(KnownProviderGoogle), string(KnownProviderGoogleVertex), string(KnownProviderOpenai), string(KnownProviderAzureOpenaiResponses), string(KnownProviderOpenaiCodex), string(KnownProviderDeepseek), string(KnownProviderGithubCopilot), string(KnownProviderXai), string(KnownProviderGroq), string(KnownProviderCerebras), string(KnownProviderOpenrouter), string(KnownProviderOrcarouter), string(KnownProviderVercelAiGateway), string(KnownProviderZai), string(KnownProviderMistral), string(KnownProviderMinimax), string(KnownProviderMinimaxCn), string(KnownProviderMoonshotai), string(KnownProviderMoonshotaiCn), string(KnownProviderHuggingface), string(KnownProviderFireworks), string(KnownProviderOpencode), string(KnownProviderOpencodeGo), string(KnownProviderKimiCoding), string(KnownProviderCloudflareWorkersAi), string(KnownProviderCloudflareAiGateway), string(KnownProviderXiaomi), string(KnownProviderXiaomiTokenPlanCn), string(KnownProviderXiaomiTokenPlanAms), string(KnownProviderXiaomiTokenPlanSgp)}
}
func (v *ThinkingLevel) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "minimal", "low", "medium", "high", "xhigh", "max")
	*v = ThinkingLevel(x)
	return e
}
func (v ThinkingLevel) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "minimal", "low", "medium", "high", "xhigh", "max")
}
func (v *ModelThinkingLevel) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "off", "minimal", "low", "medium", "high", "xhigh", "max")
	*v = ModelThinkingLevel(x)
	return e
}
func (v *ModelThinkingLevel) UnmarshalText(raw []byte) error {
	x, e := validateWireEnum(string(raw), "off", "minimal", "low", "medium", "high", "xhigh", "max")
	*v = ModelThinkingLevel(x)
	return e
}
func (v ModelThinkingLevel) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "off", "minimal", "low", "medium", "high", "xhigh", "max")
}
func (v *CacheRetention) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "none", "short", "long")
	*v = CacheRetention(x)
	return e
}
func (v CacheRetention) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "none", "short", "long")
}
func (v *Transport) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "sse", "websocket", "websocket-cached", "auto")
	*v = Transport(x)
	return e
}
func (v Transport) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "sse", "websocket", "websocket-cached", "auto")
}
func (v *ServiceTier) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "auto", "default", "flex", "scale", "priority")
	*v = ServiceTier(x)
	return e
}
func (v ServiceTier) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "auto", "default", "flex", "scale", "priority")
}
func (v *TextSignaturePhase) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "commentary", "final_answer")
	*v = TextSignaturePhase(x)
	return e
}
func (v TextSignaturePhase) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "commentary", "final_answer")
}
func (v *StopReason) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "stop", "length", "toolUse", "tool_calls", "error", "aborted")
	if x == "tool_calls" {
		x = "toolUse"
	}
	*v = StopReason(x)
	return e
}
func (v StopReason) MarshalJSON() ([]byte, error) {
	x := string(v)
	if x == "tool_calls" {
		x = "toolUse"
	}
	return encodeWireEnum(x, "stop", "length", "toolUse", "error", "aborted")
}
func (v *DoneStopReason) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "stop", "length", "toolUse")
	*v = DoneStopReason(x)
	return e
}
func (v DoneStopReason) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "stop", "length", "toolUse")
}
func (v *ErrorStopReason) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "aborted", "error")
	*v = ErrorStopReason(x)
	return e
}
func (v ErrorStopReason) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "aborted", "error")
}
func (v *ModelInput) UnmarshalJSON(raw []byte) error {
	x, e := decodeWireEnum(raw, "text", "image", "video")
	*v = ModelInput(x)
	return e
}
func (v ModelInput) MarshalJSON() ([]byte, error) {
	return encodeWireEnum(string(v), "text", "image", "video")
}
