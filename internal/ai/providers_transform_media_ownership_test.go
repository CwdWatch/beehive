package ai

import (
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestMediaDowngradePreservesSourceForLaterVisionProjection(t *testing.T) {
	messages := func() []types.Message {
		return []types.Message{
			{Role: "user", User: &types.UserMessage{Timestamp: 1, Content: types.UserContent{Blocks: []types.UserContentBlock{
				{Type: "text", Text: "inspect"}, {Type: "image", Data: "user-image", MimeType: "image/png"}, {Type: "video", Data: "user-video", MimeType: "video/mp4"},
			}}}},
			{Role: "assistant", Assistant: &types.AssistantMessage{Content: []types.AssistantContentBlock{{Type: "toolCall", ToolCall: &types.ToolCall{ID: "call", Name: "inspect"}}}, StopReason: types.StopReasonToolUse}},
			{Role: "toolResult", ToolResult: &types.ToolResultMessage{ToolCallID: "call", ToolName: "inspect", Timestamp: 2, Content: []types.UserContentBlock{
				{Type: "text", Text: "result"}, {Type: "image", Data: "tool-image", MimeType: "image/jpeg"}, {Type: "video", Data: "tool-video", MimeType: "video/webm"},
			}}},
		}
	}
	for _, tc := range []struct {
		name       string
		inputs     []types.ModelInput
		user, tool []types.UserContentBlock
	}{
		{"image downgrade", []types.ModelInput{types.ModelInputVideo}, []types.UserContentBlock{{Type: "text", Text: "inspect"}, {Type: "text", Text: nonVisionUserImagePlaceholder}, {Type: "video", Data: "user-video", MimeType: "video/mp4"}}, []types.UserContentBlock{{Type: "text", Text: "result"}, {Type: "text", Text: nonVisionToolImagePlaceholder}, {Type: "video", Data: "tool-video", MimeType: "video/webm"}}},
		{"video downgrade", []types.ModelInput{types.ModelInputImage}, []types.UserContentBlock{{Type: "text", Text: "inspect"}, {Type: "image", Data: "user-image", MimeType: "image/png"}, {Type: "text", Text: nonVideoUserVideoPlaceholder}}, []types.UserContentBlock{{Type: "text", Text: "result"}, {Type: "image", Data: "tool-image", MimeType: "image/jpeg"}, {Type: "text", Text: nonVideoToolVideoPlaceholder}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := messages()
			projected := transformMessagesWithNormalizer(original, &types.Model{Input: tc.inputs}, nil)
			if !reflect.DeepEqual(projected[0].User.Content.Blocks, tc.user) || !reflect.DeepEqual(projected[2].ToolResult.Content, tc.tool) {
				t.Fatalf("downgraded projection = %#v / %#v", projected[0].User.Content.Blocks, projected[2].ToolResult.Content)
			}
			if !reflect.DeepEqual(original, messages()) {
				t.Errorf("downgrade mutated source: %#v / %#v", original[0].User.Content.Blocks, original[2].ToolResult.Content)
			}
			later := transformMessagesWithNormalizer(original, &types.Model{Input: []types.ModelInput{types.ModelInputImage, types.ModelInputVideo}}, nil)
			want := messages()
			if !reflect.DeepEqual(later, want) {
				t.Errorf("later media projection lost source: %#v / %#v", later[0].User.Content.Blocks, later[2].ToolResult.Content)
			}
		})
	}
}
