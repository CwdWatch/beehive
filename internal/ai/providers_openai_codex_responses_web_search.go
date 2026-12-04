package ai

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func SearchBody(model, query string, numResults uint64) map[string]any {
	return map[string]any{"model": model, "store": false, "input": []any{map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": query}}}}, "tools": []any{map[string]any{"type": "web_search", "external_web_access": true}}, "tool_choice": "required", "parallel_tool_calls": false, "include": []string{"web_search_call.action.sources"}}
}
func RenderCodexSearch(items []any, numResults uint64) (string, error) {
	isObj := func(x any) map[string]any { m, _ := x.(map[string]any); return m }
	arr := func(x any) []any { a, _ := x.([]any); return a }
	searches := []map[string]any{}
	for _, x := range items {
		m := isObj(x)
		action := isObj(m["action"])
		typ, _ := action["type"].(string)
		if m["type"] == "web_search_call" && m["status"] == "completed" && (m["action"] == nil || typ == "search") {
			searches = append(searches, m)
		}
	}
	if len(searches) == 0 {
		return "", fmt.Errorf("ChatGPT did not perform a live web search")
	}
	limit := int(numResults)
	if numResults > uint64(^uint(0)>>1) {
		limit = int(^uint(0) >> 1)
	}
	type source struct{ url, title string }
	sources := []source{}
	add := func(v map[string]any) bool {
		u, ok := v["url"].(string)
		if !ok {
			return false
		}
		for _, s := range sources {
			if s.url == u {
				return true
			}
		}
		if len(sources) >= limit || strings.IndexFunc(u, func(r rune) bool { return r <= ' ' }) >= 0 {
			return false
		}
		parsed, e := url.Parse(u)
		if e != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return false
		}
		title, _ := v["title"].(string)
		if strings.TrimSpace(title) == "" {
			title = ""
		}
		sources = append(sources, source{u, title})
		return true
	}
	var text strings.Builder
	for _, x := range items {
		m := isObj(x)
		if m["type"] != "message" || m["role"] != "assistant" {
			continue
		}
		for _, part := range arr(m["content"]) {
			p := isObj(part)
			if p["type"] != "output_text" {
				continue
			}
			cited := false
			for _, ann := range arr(p["annotations"]) {
				a := isObj(ann)
				if a["type"] == "url_citation" && add(a) {
					cited = true
				}
			}
			body, _ := p["text"].(string)
			body = strings.TrimSpace(body)
			if cited && body != "" {
				if text.Len() > 0 {
					text.WriteString("\n\n")
				}
				text.WriteString(body)
			}
		}
	}
	for _, call := range searches {
		action := isObj(call["action"])
		for _, src := range arr(action["sources"]) {
			add(isObj(src))
		}
	}
	if len(sources) == 0 {
		return "", fmt.Errorf("ChatGPT web search returned no source links")
	}
	if text.Len() > 0 {
		text.WriteString("\n\n")
	}
	text.WriteString("Sources:")
	for _, s := range sources {
		if s.title != "" {
			fmt.Fprintf(&text, "\n- %s: %s", strings.NewReplacer("\r", " ", "\n", " ").Replace(s.title), s.url)
		} else {
			fmt.Fprintf(&text, "\n- %s", s.url)
		}
	}
	return text.String(), nil
}
func MarshalSearchBody(model, query string, numResults uint64) ([]byte, error) {
	return json.Marshal(SearchBody(model, query, numResults))
}

type CodexSearchResponse struct{ DoneItems []any }

func (s *CodexSearchResponse) HandleSearchEvent(data string, numResults uint64) (*string, error) {
	data = strings.TrimSpace(data)
	if data == "" || data == "[DONE]" {
		return nil, nil
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return nil, fmt.Errorf("ChatGPT web search returned an invalid stream event")
	}
	typ, _ := event["type"].(string)
	switch typ {
	case "response.output_item.done":
		if item, ok := event["item"]; ok {
			s.DoneItems = append(s.DoneItems, item)
		}
	case "response.completed", "response.done":
		response, _ := event["response"].(map[string]any)
		if status, ok := response["status"].(string); ok && status != "completed" {
			return nil, fmt.Errorf("ChatGPT web search did not complete")
		}
		items := anyArray(response["output"])
		if len(items) == 0 {
			items = s.DoneItems
		}
		rendered, err := RenderCodexSearch(items, numResults)
		if err != nil {
			return nil, err
		}
		return &rendered, nil
	case "error", "response.failed", "response.incomplete", "response.cancelled":
		return nil, fmt.Errorf("ChatGPT web search did not complete")
	}
	return nil, nil
}
func anyArray(v any) []any { a, _ := v.([]any); return a }
