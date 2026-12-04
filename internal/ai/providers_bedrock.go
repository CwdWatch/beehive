package ai

const APIBedrockConverseStream = "bedrock-converse-stream"
const (
	bedrockErrorInternalServer = "InternalServerException"
	bedrockErrorModelStream    = "ModelStreamErrorException"
	bedrockErrorValidation     = "ValidationException"
	bedrockErrorThrottling     = "ThrottlingException"
	bedrockErrorUnavailable    = "ServiceUnavailableException"
)

func bedrockErrorPrefix(name string) string {
	switch name {
	case bedrockErrorInternalServer:
		return "Internal server error"
	case bedrockErrorModelStream:
		return "Model stream error"
	case bedrockErrorValidation:
		return "Validation error"
	case bedrockErrorThrottling:
		return "Throttling error"
	case bedrockErrorUnavailable:
		return "Service unavailable"
	default:
		return name
	}
}
func bedrockExceptionMessage(name, message string) string {
	return bedrockErrorPrefix(name) + ": " + message
}

type BedrockThinkingDisplay uint8

const (
	BedrockThinkingSummarized BedrockThinkingDisplay = iota
	BedrockThinkingOmitted
)

func (v BedrockThinkingDisplay) String() string {
	if v == BedrockThinkingSummarized {
		return "summarized"
	}
	return "omitted"
}
