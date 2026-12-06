package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/csmoke66/beehive/internal/types"
)

const fileListMaxEntries = 200
const fileListMaxCombinedChars = 6000
const toolResultMaxChars = 2000
const toolResultTailChars = 500

type FileOperations struct{ Read, Written, Edited map[string]struct{} }

func (f *FileOperations) ensure() {
	if f.Read == nil {
		f.Read = map[string]struct{}{}
	}
	if f.Written == nil {
		f.Written = map[string]struct{}{}
	}
	if f.Edited == nil {
		f.Edited = map[string]struct{}{}
	}
}
func setSlice(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for item := range set {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}
func fileListChars(read, modified []string) int {
	n := 0
	for _, value := range read {
		n += utf8.RuneCountInString(value) + 1
	}
	for _, value := range modified {
		n += utf8.RuneCountInString(value) + 1
	}
	return n
}
func ComputeFileLists(ops FileOperations) ([]string, []string) {
	modifiedSet := map[string]struct{}{}
	for path := range ops.Edited {
		modifiedSet[path] = struct{}{}
	}
	for path := range ops.Written {
		modifiedSet[path] = struct{}{}
	}
	read := make([]string, 0)
	for path := range ops.Read {
		if _, modified := modifiedSet[path]; !modified {
			read = append(read, path)
		}
	}
	sort.Strings(read)
	if len(read) > fileListMaxEntries {
		read = read[:fileListMaxEntries]
	}
	modified := setSlice(modifiedSet)
	if len(modified) > fileListMaxEntries {
		modified = modified[:fileListMaxEntries]
	}
	for len(read) > 0 && fileListChars(read, modified) > fileListMaxCombinedChars {
		read = read[:len(read)-1]
	}
	for len(modified) > 0 && len(read) == 0 && fileListChars(read, modified) > fileListMaxCombinedChars {
		modified = modified[:len(modified)-1]
	}
	return read, modified
}
func FormatFileOperations(read, modified []string) string {
	parts := make([]string, 0, 2)
	if len(read) > 0 {
		parts = append(parts, "<read-files>\n"+strings.Join(read, "\n")+"\n</read-files>")
	}
	if len(modified) > 0 {
		parts = append(parts, "<modified-files>\n"+strings.Join(modified, "\n")+"\n</modified-files>")
	}
	if len(parts) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(parts, "\n\n")
}
func StripFileListBlocks(summary string) string {
	result := strings.Builder{}
	rest := summary
	for {
		pos, tag := -1, ""
		for _, candidate := range []string{"read-files", "modified-files"} {
			if i := strings.Index(rest, "<"+candidate+">"); i >= 0 && (pos < 0 || i < pos) {
				pos, tag = i, candidate
			}
		}
		if pos < 0 {
			result.WriteString(rest)
			break
		}
		after := pos + len(tag) + 2
		close := strings.Index(rest[after:], "</"+tag+">")
		if close < 0 {
			result.WriteString(rest[:after])
			rest = rest[after:]
			continue
		}
		result.WriteString(strings.TrimRight(rest[:pos], "\n"))
		rest = rest[after+close+len(tag)+3:]
	}
	return strings.TrimRight(result.String(), "\n")
}
func truncateForSummary(text string, maxChars int) string {
	runes := []rune(text)
	count := len(runes)
	if count <= maxChars {
		return text
	}
	marker := fmt.Sprintf("[... %d characters truncated; first %d and last %d kept ...]", count, maxChars, toolResultTailChars)
	head := maxChars - toolResultTailChars - utf8.RuneCountInString(marker) - 4
	if head < 0 {
		head = 0
	}
	elided := count - head - toolResultTailChars
	return string(runes[:head]) + fmt.Sprintf("\n\n[... %d characters truncated; first %d and last %d kept ...]\n\n", elided, head, toolResultTailChars) + string(runes[count-toolResultTailChars:])
}
func UserText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var out strings.Builder
	for _, block := range blocks {
		var kind, value string
		_ = json.Unmarshal(block["type"], &kind)
		if kind == "text" {
			_ = json.Unmarshal(block["text"], &value)
			out.WriteString(value)
		}
	}
	return out.String()
}
func decodeMessage(msg types.AgentMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(msg.Raw, &obj)
	return obj
}
func textField(obj map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(obj[key], &value)
	return value
}
func decodeMap(raw json.RawMessage) map[string]json.RawMessage {
	var value map[string]json.RawMessage
	_ = json.Unmarshal(raw, &value)
	return value
}
func appendPath(dst map[string]struct{}, path string) {
	if path != "" {
		dst[path] = struct{}{}
	}
}

// ExtractFileOpsFromMessage observes edit calls and Python edit-skill diffs.
func ExtractFileOpsFromMessage(message types.AgentMessage, ops *FileOperations) {
	ops.ensure()
	obj := decodeMessage(message)
	switch message.Role {
	case "assistant":
		var content []json.RawMessage
		_ = json.Unmarshal(obj["content"], &content)
		for _, raw := range content {
			block := decodeMap(raw)
			if textField(block, "type") != "toolCall" && textField(block, "type") != "tool_call" {
				continue
			}
			name := textField(block, "name")
			args := decodeMap(block["arguments"])
			if name == "edit" {
				appendPath(ops.Edited, textField(args, "path"))
			}
		}
	case "toolResult":
		toolName := textField(obj, "toolName")
		if !strings.Contains(strings.ToLower(toolName), "python") {
			return
		}
		details := decodeMap(obj["details"])
		var diffs []json.RawMessage
		_ = json.Unmarshal(details["diffs"], &diffs)
		for _, diff := range diffs {
			appendPath(ops.Edited, textField(decodeMap(diff), "path"))
		}
	}
}
func SerializeConversation(messages []types.AgentMessage) string {
	parts := make([]string, 0)
	indices := map[string]int{}
	next := 0
	for _, message := range messages {
		obj := decodeMessage(message)
		switch message.Role {
		case "user":
			content := UserText(obj["content"])
			if content != "" {
				parts = append(parts, "[User]: "+content)
			}
		case "assistant":
			var blocks []json.RawMessage
			_ = json.Unmarshal(obj["content"], &blocks)
			texts, thoughts, calls := []string{}, []string{}, []string{}
			for _, raw := range blocks {
				block := decodeMap(raw)
				switch textField(block, "type") {
				case "text":
					texts = append(texts, textField(block, "text"))
				case "thinking":
					thoughts = append(thoughts, textField(block, "thinking"))
				case "toolCall", "tool_call":
					name := textField(block, "name")
					id := textField(block, "id")
					args := decodeMap(block["arguments"])
					keys := make([]string, 0, len(args))
					for key := range args {
						keys = append(keys, key)
					}
					sort.Strings(keys)
					pairs := make([]string, 0, len(keys))
					for _, key := range keys {
						var value any
						decoder := json.NewDecoder(bytes.NewReader(args[key]))
						decoder.UseNumber()
						_ = decoder.Decode(&value)
						var encoded bytes.Buffer
						encoder := json.NewEncoder(&encoded)
						encoder.SetEscapeHTML(false)
						_ = encoder.Encode(value)
						pairs = append(pairs, fmt.Sprintf("%s=%s", key, strings.TrimSuffix(encoded.String(), "\n")))
					}
					next++
					indices[id] = next
					calls = append(calls, fmt.Sprintf("#%d %s(%s)", next, name, strings.Join(pairs, ", ")))
				}
			}
			if len(thoughts) > 0 {
				parts = append(parts, "[Assistant thinking]: "+strings.Join(thoughts, "\n"))
			}
			if len(texts) > 0 {
				parts = append(parts, "[Assistant]: "+strings.Join(texts, "\n"))
			}
			if len(calls) > 0 {
				parts = append(parts, "[Assistant tool calls]: "+strings.Join(calls, "; "))
			}
		case "toolResult":
			content := UserText(obj["content"])
			if content == "" {
				continue
			}
			suffix := ""
			if i, ok := indices[textField(obj, "toolCallId")]; ok {
				suffix = fmt.Sprintf(" #%d", i)
			}
			name := textField(obj, "toolName")
			isError := string(obj["isError"]) == "true"
			label := fmt.Sprintf("[Tool result (%s)%s]", name, suffix)
			if isError {
				label = fmt.Sprintf("[Tool result (%s, error)%s]", name, suffix)
			}
			parts = append(parts, label+": "+truncateForSummary(content, toolResultMaxChars))
		case "custom":
			content := UserText(obj["content"])
			if content != "" {
				parts = append(parts, "[Custom]: "+content)
			}
		case "bashExecution":
			parts = append(parts, "[Bash execution]: "+textField(obj, "command"))
		case "branchSummary":
			parts = append(parts, "[Branch summary]: "+textField(obj, "summary"))
		case "compactionSummary":
			parts = append(parts, "[Compaction summary]: "+textField(obj, "summary"))
		}
	}
	return strings.Join(parts, "\n\n")
}

const SummarizationSystemPrompt = "You are a context summarization assistant. Your task is to read a conversation between a user and an AI coding assistant, then produce a structured summary following the exact format specified.\n\nDo NOT continue the conversation. Do NOT respond to any questions in the conversation. ONLY output the structured summary."
