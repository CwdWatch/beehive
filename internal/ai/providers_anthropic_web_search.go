package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const (
	anthropicSearchURL              = "https://api.anthropic.com/v1/messages"
	anthropicSearchModel            = "claude-haiku-4-5-20251001"
	maxAnthropicSearchQueryBytes    = 8 * 1024
	maxAnthropicSearchResponseBytes = 2 * 1024 * 1024
	maxAnthropicSearchResults       = 20
	maxAnthropicSearchURLBytes      = 2048
	maxAnthropicSearchTitleChars    = 256
)

var anthropicSearchClient = func() *http.Client {
	client := NewHTTPClient()
	client.Timeout = 55 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}()

// searchClaudeWeb returns only source links supplied by Anthropic's hosted search tool.
func searchClaudeWeb(token, query string, numResults uint64) (string, error) {
	if !isOAuthToken(token) {
		return "", errors.New("Claude web search requires a Claude login")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("Claude web search requires a nonempty query")
	}
	if len(query) > maxAnthropicSearchQueryBytes {
		return "", errors.New("Claude web search query was too long")
	}
	limit := maxAnthropicSearchResults
	if numResults == 0 {
		return "", errors.New("Claude web search numResults must be a positive integer")
	}
	if numResults < uint64(limit) {
		limit = int(numResults)
	}
	req, err := anthropicSearchRequest(token, query, limit)
	if err != nil {
		return "", err
	}
	response, err := anthropicSearchClient.Do(req)
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "", errors.New("Claude web search timed out")
		}
		return "", errors.New("Could not connect to Claude web search")
	}
	defer response.Body.Close()
	if err := checkAnthropicSearchStatus(response.StatusCode); err != nil {
		return "", err
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxAnthropicSearchResponseBytes+1))
	if err != nil {
		return "", errors.New("Claude web search response was interrupted")
	}
	if len(body) > maxAnthropicSearchResponseBytes {
		return "", errors.New("Claude web search response was too large")
	}
	var message map[string]any
	if json.Unmarshal(body, &message) != nil {
		return "", errors.New("Claude web search returned an invalid response")
	}
	return renderClaudeWebSearch(message, token, limit)
}

func anthropicSearchRequest(token, query string, limit int) (*http.Request, error) {
	payload := map[string]any{
		"model":      anthropicSearchModel,
		"max_tokens": 1024,
		"system":     fmt.Sprintf("Use live web search for the user's query. Cite up to %d relevant sources.", limit),
		"messages":   []any{map[string]any{"role": "user", "content": query}},
		"tools":      []any{map[string]any{"type": "web_search_20250305", "name": "web_search", "max_uses": 1}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, anthropicSearchURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("anthropic-version", anthropicVersion)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func checkAnthropicSearchStatus(status int) error {
	if status == http.StatusUnauthorized {
		return errors.New("Claude web search requires a Claude login")
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("Claude web search request failed (HTTP %d)", status)
	}
	return nil
}

func renderClaudeWebSearch(message map[string]any, token string, limit int) (string, error) {
	if message["type"] != "message" || message["role"] != "assistant" || message["stop_reason"] != "end_turn" {
		return "", errors.New("Claude web search did not complete")
	}
	blocks, ok := message["content"].([]any)
	if !ok {
		return "", errors.New("Claude web search returned an invalid response")
	}
	type result struct {
		url   string
		title string
	}
	results := make([]result, 0)
	for _, value := range blocks {
		block, ok := value.(map[string]any)
		if !ok || block["type"] != "web_search_tool_result" {
			continue
		}
		hits, ok := block["content"].([]any)
		if !ok {
			return "", errors.New("Claude's hosted web search failed")
		}
		for _, hitValue := range hits {
			hit, ok := hitValue.(map[string]any)
			if !ok || hit["type"] != "web_search_result" {
				continue
			}
			rawURL, _ := hit["url"].(string)
			if !validAnthropicSearchURL(rawURL, token) {
				continue
			}
			title, _ := hit["title"].(string)
			results = append(results, result{rawURL, title})
		}
	}
	if len(results) == 0 {
		return "", errors.New("Claude web search returned no source links")
	}
	seen := make(map[string]bool)
	ordered := make([]result, 0, len(results))
	for _, value := range blocks {
		block, ok := value.(map[string]any)
		if !ok || block["type"] != "text" {
			continue
		}
		citations, ok := block["citations"].([]any)
		if !ok {
			continue
		}
		for _, citationValue := range citations {
			citation, ok := citationValue.(map[string]any)
			if !ok || citation["type"] != "web_search_result_location" {
				continue
			}
			if rawURL, ok := citation["url"].(string); ok {
				for _, item := range results {
					if item.url == rawURL {
						ordered = append(ordered, item)
						break
					}
				}
			}
		}
	}
	ordered = append(ordered, results...)
	var out strings.Builder
	out.WriteString("Sources:")
	count := 0
	for _, item := range ordered {
		if seen[item.url] {
			continue
		}
		seen[item.url] = true
		out.WriteString("\n- ")
		title := strings.TrimSpace(item.title)
		if title != "" && !strings.Contains(title, token) {
			out.WriteString(limitAnthropicSearchTitle(title))
			out.WriteString(": ")
		}
		out.WriteString(item.url)
		count++
		if count == limit {
			break
		}
	}
	return out.String(), nil
}

func validAnthropicSearchURL(rawURL, token string) bool {
	if len(rawURL) > maxAnthropicSearchURLBytes || strings.Contains(rawURL, token) {
		return false
	}
	for _, char := range rawURL {
		if unicode.IsSpace(char) || unicode.IsControl(char) || char == '\\' {
			return false
		}
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return false
	}
	if parsed.User != nil {
		username := parsed.User.Username()
		_, hasPassword := parsed.User.Password()
		if username != "" || hasPassword {
			return false
		}
	}
	return parsed.Scheme == "https" || parsed.Scheme == "http"
}
func limitAnthropicSearchTitle(title string) string {
	var out strings.Builder
	count := 0
	for _, char := range title {
		if count == maxAnthropicSearchTitleChars {
			break
		}
		if unicode.IsControl(char) || unicode.IsSpace(char) {
			out.WriteByte(' ')
		} else {
			out.WriteRune(char)
		}
		count++
	}
	return out.String()
}
