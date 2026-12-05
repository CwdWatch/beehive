package ai

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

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

type BedrockOptions struct {
	Base                StreamOptions
	Region              *string
	Profile             *string
	ToolChoice          *BedrockToolChoice
	Reasoning           *ModelThinkingLevel
	ThinkingBudgets     *ThinkingBudgets
	InterleavedThinking *bool
	ThinkingDisplay     *BedrockThinkingDisplay
	RequestMetadata     map[string]string
	BearerToken         *string
}

func BedrockOptionsFromBase(base StreamOptions) BedrockOptions { return BedrockOptions{Base: base} }

type BedrockHTTPError struct {
	Name    string
	Message string
}

func bedrockHTTPError(status int, body string, headers map[string]string) BedrockHTTPError {
	var parsed map[string]any
	_ = json.Unmarshal([]byte(body), &parsed)
	getString := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := parsed[k].(string); ok {
				return v
			}
		}
		return ""
	}
	name := getString("code", "Code", "__type", "errorType")
	if name != "" {
		if i := strings.LastIndex(name, "#"); i >= 0 {
			name = name[i+1:]
		}
	} else if v, ok := headers["x-amzn-errortype"]; ok {
		name = strings.SplitN(v, ":", 2)[0]
	} else {
		name = strconv.Itoa(status)
	}
	message := getString("message", "Message")
	if message == "" {
		message = "UnknownError"
	}
	return BedrockHTTPError{Name: name, Message: bedrockExceptionMessage(name, message)}
}

type BedrockToolChoice struct {
	Kind string
	Name string
}

func (c BedrockToolChoice) MarshalJSON() ([]byte, error) {
	switch c.Kind {
	case "auto", "any", "none":
		return json.Marshal(struct {
			Type string `json:"type"`
		}{c.Kind})
	case "tool":
		return json.Marshal(struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}{"tool", c.Name})
	default:
		return nil, fmt.Errorf("unknown Bedrock tool choice %q", c.Kind)
	}
}
