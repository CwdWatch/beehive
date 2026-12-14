package ai

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func attachmentMessages() []types.Message {
	txt := base64.StdEncoding.EncodeToString([]byte("hello notes"))
	return []types.Message{{Role: "user", User: &UserMessage{Content: UserContent{Blocks: []UserContentBlock{
		{Type: "text", Text: "look"},
		{Type: "file", Data: "UERG", MimeType: "application/pdf", Name: "a.pdf"},
		{Type: "audio", Data: "UklGRg==", MimeType: "audio/wav"},
		{Type: "file", Data: txt, MimeType: "text/plain", Name: "n.txt"},
		{Type: "file", Data: "AAAA", MimeType: "application/zip", Name: "z.zip"},
		{Type: "audio", Data: "AAAA", MimeType: "audio/ogg"},
	}}}}}
}

func attachmentModel(api, provider string, inputs ...types.ModelInput) types.Model {
	return types.Model{ID: "m", Provider: provider, Api: api, Input: append([]types.ModelInput{types.ModelInputText}, inputs...)}
}

func TestAttachmentBlockJSONRoundTrip(t *testing.T) {
	in := UserContentBlock{Type: "file", Data: "UERG", MimeType: "application/pdf", Name: "a.pdf"}
	raw, err := json.Marshal(in)
	if err != nil || string(raw) != `{"data":"UERG","mimeType":"application/pdf","name":"a.pdf","type":"file"}` {
		t.Fatalf("%s %v", raw, err)
	}
	var out UserContentBlock
	if err := json.Unmarshal(raw, &out); err != nil || out.Type != "file" || out.Name != "a.pdf" || out.Data != "UERG" {
		t.Fatalf("%#v %v", out, err)
	}
	var audio UserContentBlock
	if err := json.Unmarshal([]byte(`{"type":"audio","data":"AA","mimeType":"audio/wav"}`), &audio); err != nil || audio.Type != "audio" {
		t.Fatalf("%#v %v", audio, err)
	}
}

func TestAttachmentIsNotTreatedAsImage(t *testing.T) {
	if _, _, ok := (UserContentBlock{Type: "file", Data: "AA", MimeType: "application/pdf"}).ImageValue(); ok {
		t.Fatal("file block read as image")
	}
}

func TestAnthropicAttachments(t *testing.T) {
	model := attachmentModel("anthropic-messages", "anthropic", types.ModelInputFile)
	got := ConvertMessages(&Context{Messages: attachmentMessages()}, &model, false, nil)
	blocks := got[0].(map[string]any)["content"].([]any)
	want := []any{
		map[string]any{"type": "text", "text": "look"},
		map[string]any{"type": "document", "title": "a.pdf", "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": "UERG"}},
		map[string]any{"type": "text", "text": nonAudioUserPlaceholder},
		map[string]any{"type": "document", "title": "n.txt", "source": map[string]any{"type": "text", "media_type": "text/plain", "data": "hello notes"}},
		map[string]any{"type": "text", "text": "(file omitted: z.zip (application/zip) cannot be sent to this provider)"},
		map[string]any{"type": "text", "text": nonAudioUserPlaceholder},
	}
	if !reflect.DeepEqual(blocks, want) {
		t.Fatalf("%#v", blocks)
	}
}

func TestAnthropicFileWithoutModelSupportBecomesPlaceholder(t *testing.T) {
	model := attachmentModel("anthropic-messages", "anthropic")
	got := ConvertMessages(&Context{Messages: attachmentMessages()}, &model, false, nil)
	if s, _ := json.Marshal(got); strings.Contains(string(s), `"type":"document"`) || strings.Contains(string(s), nonFileUserPlaceholder) == false {
		t.Fatalf("%s", s)
	}
}

func TestResponsesAttachments(t *testing.T) {
	model := attachmentModel("openai-responses", "openai", types.ModelInputFile, types.ModelInputAudio)
	got := ConvertResponsesMessagesForModel(model, Context{Messages: attachmentMessages()}, []string{"openai"}, false)
	parts := got[0].(map[string]any)["content"].([]any)
	want := []any{
		map[string]any{"type": "input_text", "text": "look"},
		map[string]any{"type": "input_file", "filename": "a.pdf", "file_data": "data:application/pdf;base64,UERG"},
		// The Responses backend rejects input_audio.data with "Missing required parameter: audio_url".
		map[string]any{"type": "input_audio", "audio_url": "data:audio/wav;base64,UklGRg=="},
		map[string]any{"type": "input_text", "text": "File n.txt:\nhello notes"},
		map[string]any{"type": "input_text", "text": "(file omitted: z.zip (application/zip) cannot be sent to this provider)"},
		map[string]any{"type": "input_text", "text": "(audio omitted: audio/ogg is not wav or mp3)"},
	}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("%#v", parts)
	}
}

func TestResponsesAttachmentsWithoutModelSupportBecomePlaceholders(t *testing.T) {
	model := attachmentModel("openai-codex-responses", "openai-codex")
	got := ConvertResponsesMessagesForModel(model, Context{Messages: attachmentMessages()}, []string{"openai-codex"}, false)
	s, _ := json.Marshal(got)
	if strings.Contains(string(s), "input_file") || strings.Contains(string(s), "input_audio") || !strings.Contains(string(s), nonAudioUserPlaceholder) || !strings.Contains(string(s), nonFileUserPlaceholder) {
		t.Fatalf("%s", s)
	}
}

func TestCompletionsAttachments(t *testing.T) {
	model := attachmentModel("openai-completions", "openrouter", types.ModelInputFile, types.ModelInputAudio)
	got := ConvertOpenAICompletionMessages(&model, &Context{Messages: attachmentMessages()}, OpenAICompatSettings{})
	parts := got[0]["content"].([]map[string]any)
	want := []map[string]any{
		{"type": "text", "text": "look"},
		{"type": "file", "file": map[string]any{"filename": "a.pdf", "file_data": "data:application/pdf;base64,UERG"}},
		{"type": "input_audio", "input_audio": map[string]any{"data": "UklGRg==", "format": "wav"}},
		{"type": "text", "text": "File n.txt:\nhello notes"},
		{"type": "text", "text": "(file omitted: z.zip (application/zip) cannot be sent to this provider)"},
		{"type": "text", "text": "(audio omitted: audio/ogg is not wav or mp3)"},
	}
	if !reflect.DeepEqual(parts, want) {
		t.Fatalf("%#v", parts)
	}
}

func TestCompletionsAttachmentsWithoutModelSupportBecomePlaceholders(t *testing.T) {
	model := attachmentModel("openai-completions", "deepseek")
	got := ConvertOpenAICompletionMessages(&model, &Context{Messages: attachmentMessages()}, OpenAICompatSettings{})
	s, _ := json.Marshal(got)
	if strings.Contains(string(s), `"file"`) || strings.Contains(string(s), "input_audio") || !strings.Contains(string(s), nonAudioUserPlaceholder) {
		t.Fatalf("%s", s)
	}
}
