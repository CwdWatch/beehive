package ai

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func mediaBaseType(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	return strings.ToLower(strings.TrimSpace(base))
}

func isPDFMime(mime string) bool { return mediaBaseType(mime) == "application/pdf" }

// textFileContent decodes a text-like file attachment so it can be sent as plain text.
func textFileContent(p UserBlockPayload) (string, bool) {
	mime := mediaBaseType(p.MimeType)
	if !strings.HasPrefix(mime, "text/") && mime != "application/json" {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("File %s:\n%s", attachmentName(p), raw), true
}

func attachmentName(p UserBlockPayload) string {
	if p.Name != "" {
		return p.Name
	}
	return "attachment"
}

// audioFormat maps a MIME type to the format name chat-completions and Responses accept.
func audioFormat(mime string) (string, bool) {
	switch mediaBaseType(mime) {
	case "audio/wav", "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return "wav", true
	case "audio/mpeg", "audio/mp3":
		return "mp3", true
	}
	return "", false
}

func unsupportedAudioText(p UserBlockPayload) string {
	return fmt.Sprintf("(audio omitted: %s is not wav or mp3)", p.MimeType)
}

func unsupportedFileText(p UserBlockPayload) string {
	return fmt.Sprintf("(file omitted: %s (%s) cannot be sent to this provider)", attachmentName(p), p.MimeType)
}

func fileDataURL(p UserBlockPayload) string {
	return "data:" + p.MimeType + ";base64," + p.Data
}

// anthropicDocumentBlock sends PDFs as base64 documents and text files as text documents.
func anthropicDocumentBlock(p UserBlockPayload) map[string]any {
	if isPDFMime(p.MimeType) {
		return map[string]any{"type": "document", "title": attachmentName(p), "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": p.Data}}
	}
	if _, ok := textFileContent(p); ok {
		if raw, err := base64.StdEncoding.DecodeString(p.Data); err == nil {
			return map[string]any{"type": "document", "title": attachmentName(p), "source": map[string]any{"type": "text", "media_type": "text/plain", "data": string(raw)}}
		}
	}
	return map[string]any{"type": "text", "text": unsupportedFileText(p)}
}

func responsesAttachmentPart(p UserBlockPayload) map[string]any {
	text := func(s string) map[string]any {
		return map[string]any{"type": "input_text", "text": SanitizeSurrogates(s)}
	}
	if p.Kind == "audio" {
		format, ok := audioFormat(p.MimeType)
		if !ok {
			return text(unsupportedAudioText(p))
		}
		return map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": p.Data, "format": format}}
	}
	if isPDFMime(p.MimeType) {
		return map[string]any{"type": "input_file", "filename": attachmentName(p), "file_data": fileDataURL(p)}
	}
	if s, ok := textFileContent(p); ok {
		return text(s)
	}
	return text(unsupportedFileText(p))
}

func completionsAttachmentPart(p UserBlockPayload) map[string]any {
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": SanitizeSurrogates(s)} }
	if p.Kind == "audio" {
		format, ok := audioFormat(p.MimeType)
		if !ok {
			return text(unsupportedAudioText(p))
		}
		return map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": p.Data, "format": format}}
	}
	if isPDFMime(p.MimeType) {
		return map[string]any{"type": "file", "file": map[string]any{"filename": attachmentName(p), "file_data": fileDataURL(p)}}
	}
	if s, ok := textFileContent(p); ok {
		return text(s)
	}
	return text(unsupportedFileText(p))
}
