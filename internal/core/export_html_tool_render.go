package core

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
)

var TemplateRenderedTools = [...]string{"bash", "edit"}

type RenderedToolHtml struct {
	CallHTML            *string `json:"callHtml,omitempty"`
	ResultHTMLCollapsed *string `json:"resultHtmlCollapsed,omitempty"`
	ResultHTMLExpanded  *string `json:"resultHtmlExpanded,omitempty"`
}
type RenderedToolResult struct{ Collapsed, Expanded *string }

// ToolHtmlRenderer renders custom tool calls and results for session exports.
type ToolHtmlRenderer interface {
	RenderCall(id, name string, args any) *string
	RenderResult(id, name string, result []any, details any, isError bool) *RenderedToolResult
}

func isTemplateTool(name string) bool { return name == "bash" || name == "edit" }

// PreRenderCustomTools renders custom tool content, keyed by call id.
func PreRenderCustomTools(entries []json.RawMessage, r ToolHtmlRenderer) *types.OrderedObject {
	out := types.NewOrderedObject()
	for _, rawEntry := range entries {
		var entry map[string]any
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			continue
		}
		msg, ok := entry["message"].(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		blocks, _ := msg["content"].([]any)
		if role == "assistant" {
			for _, b := range blocks {
				x, ok := b.(map[string]any)
				if !ok || x["type"] != "toolCall" {
					continue
				}
				id, iok := x["id"].(string)
				name, nok := x["name"].(string)
				if !iok || !nok || isTemplateTool(name) {
					continue
				}
				if rendered := r.RenderCall(id, name, x["arguments"]); rendered != nil {
					raw, _ := json.Marshal(RenderedToolHtml{CallHTML: rendered})
					out.Set(id, raw)
				}
			}
		}
		if role == "toolResult" {
			id, ok := msg["toolCallId"].(string)
			if !ok {
				continue
			}
			name, _ := msg["toolName"].(string)
			old, exists := out.Values[id]
			if !exists && isTemplateTool(name) {
				continue
			}
			res, _ := msg["content"].([]any)
			details := msg["details"]
			isErr, _ := msg["isError"].(bool)
			rr := r.RenderResult(id, name, res, details, isErr)
			if rr == nil {
				continue
			}
			merged := RenderedToolHtml{}
			if exists {
				_ = json.Unmarshal(old, &merged)
			}
			merged.ResultHTMLCollapsed = rr.Collapsed
			merged.ResultHTMLExpanded = rr.Expanded
			raw, _ := json.Marshal(merged)
			out.Set(id, raw)
		}
	}
	if len(out.Keys) == 0 {
		return nil
	}
	return &out
}
