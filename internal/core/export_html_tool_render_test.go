package core

import (
	"encoding/json"
	"testing"
)

type testToolRenderer struct{}

func (testToolRenderer) RenderCall(id, name string, args any) *string {
	if name != "custom" {
		return nil
	}
	value := "<call:" + id + ">"
	return &value
}
func (testToolRenderer) RenderResult(id, name string, result []any, details any, isError bool) *RenderedToolResult {
	if name != "custom" {
		return nil
	}
	collapsed, expanded := "collapsed", "expanded"
	return &RenderedToolResult{Collapsed: &collapsed, Expanded: &expanded}
}
func TestPreRenderCustomToolsMergesCallAndResult(t *testing.T) {
	entries := []json.RawMessage{
		json.RawMessage(`{"message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"custom","arguments":{}}]}}`),
		json.RawMessage(`{"message":{"role":"toolResult","toolCallId":"c1","toolName":"custom","content":[],"isError":false}}`),
		json.RawMessage(`{"message":{"role":"assistant","content":[{"type":"toolCall","id":"b1","name":"bash","arguments":{}}]}}`),
	}
	rendered := PreRenderCustomTools(entries, testToolRenderer{})
	if rendered == nil || len(rendered.Keys) != 1 || rendered.Keys[0] != "c1" {
		t.Fatalf("rendered keys: %#v", rendered)
	}
	var got RenderedToolHtml
	if err := json.Unmarshal(rendered.Values["c1"], &got); err != nil {
		t.Fatal(err)
	}
	if got.CallHTML == nil || *got.CallHTML != "<call:c1>" || got.ResultHTMLCollapsed == nil || *got.ResultHTMLCollapsed != "collapsed" || got.ResultHTMLExpanded == nil || *got.ResultHTMLExpanded != "expanded" {
		t.Fatalf("rendered result: %#v", got)
	}
}
