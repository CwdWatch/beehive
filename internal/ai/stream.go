package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"math"
	"unicode/utf8"
)

const toolEnvelopeChars uint64 = 48

func estimatedInputTokens(context *Context) uint64 {
	if context == nil {
		return 0
	}
	var chars uint64
	if context.SystemPrompt != nil {
		chars += runeCount(*context.SystemPrompt)
	}
	for _, tool := range context.Tools {
		if encoded, e := json.Marshal(tool); e == nil {
			chars = satAdd(chars, toolEnvelopeChars+runeCount(string(encoded)))
		}
	}
	for _, m := range context.Messages {
		switch {
		case m.User != nil:
			if len(m.User.Content.Blocks) == 0 {
				chars = satAdd(chars, runeCount(m.User.Content.Text))
			} else {
				chars = satAdd(chars, userContentBlockChars(m.User.Content.Blocks))
			}
		case m.Assistant != nil:
			for _, b := range m.Assistant.Content {
				switch b.Type {
				case "text":
					if b.Text != nil {
						chars = satAdd(chars, runeCount(b.Text.Text))
					}
				case "thinking":
					if b.Thinking != nil {
						chars = satAdd(chars, runeCount(b.Thinking.Thinking))
					}
				case "toolCall":
					if b.ToolCall != nil {
						chars = satAdd(chars, runeCount(b.ToolCall.Name))
						if data, e := json.Marshal(b.ToolCall.Arguments); e == nil {
							chars = satAdd(chars, runeCount(string(data)))
						}
					}
				}
			}
		case m.ToolResult != nil:
			chars = satAdd(chars, userContentBlockChars(m.ToolResult.Content))
		}
	}
	return chars / 4
}
func userContentBlockChars(blocks []types.UserContentBlock) uint64 {
	var chars uint64
	for _, b := range blocks {
		switch b.Type {
		case "text":
			chars = satAdd(chars, runeCount(b.Text))
		case "image":
			chars = satAdd(chars, 4800)
		case "video":
			chars = satAdd(chars, types.VideoEstimatedTokens*4)
		default:
			if len(b.Raw) > 0 {
				chars = satAdd(chars, runeCount(string(b.Raw)))
			}
		}
	}
	return chars
}
func runeCount(s string) uint64 { return uint64(utf8.RuneCountInString(s)) }
func satAdd(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}
func clampOutputBudget(model *Model, context *Context, options *StreamOptions) {
	if model == nil || options == nil || model.ContextWindow == 0 {
		return
	}
	requested := options.MaxTokens
	if requested == nil {
		requested = DefaultRequestMaxTokens(*model)
	}
	if requested == nil {
		return
	}
	input := estimatedInputTokens(context)
	available := uint64(0)
	if input < model.ContextWindow {
		available = model.ContextWindow - input
	}
	if *requested > available && available > 0 {
		options.MaxTokens = &available
	}
}
func resolveProvider(api string) (Provider, error) {
	EnsureBuiltins()
	p := GetAPIProvider(api)
	if p == nil {
		return nil, fmt.Errorf("No API provider registered for api: %s", api)
	}
	return p, nil
}
func Stream(model *Model, context *Context, options *StreamOptions) (*AssistantMessageEventStream, error) {
	if model == nil || context == nil {
		return nil, errors.New("model and context are required")
	}
	provider, err := resolveProvider(model.Api)
	if err != nil {
		return nil, err
	}
	opts := options
	if opts != nil {
		copy := *opts
		clampOutputBudget(model, context, &copy)
		opts = &copy
	}
	return provider.Stream(*model, *context, opts), nil
}
func Complete(model *Model, context *Context, options *StreamOptions) (*types.AssistantMessage, error) {
	stream, err := Stream(model, context, options)
	if err != nil {
		return nil, err
	}
	message := stream.Result()
	if message == nil {
		return nil, errors.New("provider stream ended without a final assistant message")
	}
	return message, nil
}
func StreamSimple(model *Model, context *Context, options *SimpleStreamOptions) (*AssistantMessageEventStream, error) {
	if model == nil || context == nil {
		return nil, errors.New("model and context are required")
	}
	provider, err := resolveProvider(model.Api)
	if err != nil {
		return nil, err
	}
	var opts *SimpleStreamOptions
	if options != nil {
		copy := *options
		clampOutputBudget(model, context, &copy.Base)
		opts = &copy
	} else {
		copy := SimpleStreamOptions{}
		clampOutputBudget(model, context, &copy.Base)
		opts = &copy
	}
	return provider.StreamSimple(*model, *context, opts), nil
}
func CompleteSimple(model *Model, context *Context, options *SimpleStreamOptions) (*types.AssistantMessage, error) {
	stream, err := StreamSimple(model, context, options)
	if err != nil {
		return nil, err
	}
	message := stream.Result()
	if message == nil {
		return nil, errors.New("provider stream ended without a final assistant message")
	}
	return message, nil
}
