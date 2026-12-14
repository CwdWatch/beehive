package ai

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSearchChatGPTWebSelectsPreferredModelAndAppliesDaybreak(t *testing.T) {
	claims, err := json.Marshal(map[string]any{"https://api.openai.com/auth": map[string]string{"chatgpt_account_id": "acct"}})
	if err != nil {
		t.Fatal(err)
	}
	token := "header." + base64.RawURLEncoding.EncodeToString(claims) + ".signature"
	codexCatalog.Lock()
	previous := codexCatalog.entry
	codexCatalog.entry = &codexCatalogCache{
		identity: sha256.Sum256([]byte(token)),
		expires:  time.Now().Add(time.Minute),
		models: []CatalogModel{
			{Slug: "gpt-5", Searchable: true, Priority: 1},
			{Slug: "gpt-6-luna", Searchable: true, Priority: 9, DaybreakBlue: true},
		},
	}
	codexCatalog.Unlock()
	defer func() {
		codexCatalog.Lock()
		codexCatalog.entry = previous
		codexCatalog.Unlock()
	}()

	requestBody := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requestBody <- body
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"web_search_call\",\"status\":\"completed\",\"action\":{\"type\":\"search\",\"sources\":[{\"url\":\"https://example.org/source\",\"title\":\"Example\"}]}},{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Sourced result.\",\"annotations\":[{\"type\":\"url_citation\",\"title\":\"Example\",\"url\":\"https://example.org/source\"}]}]}]}}\n\n")
	}))
	defer server.Close()

	got, err := searchChatGPTWebAt(context.Background(), token, "query", 1, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if got != "Sourced result.\n\nSources:\n- Example: https://example.org/source" {
		t.Fatalf("search result = %q", got)
	}
	body := <-requestBody
	if body["model"] != "gpt-6-luna" || body["stream"] != true {
		t.Fatalf("request model or stream flag = %#v", body)
	}
	instructions, _ := body["instructions"].(string)
	if instructions == "" {
		t.Fatal("request instructions are missing")
	}
	access, _ := body["access_programs"].(map[string]any)
	if access["cyber"] != "daybreak_blue" {
		t.Fatalf("daybreak access programs = %#v", access)
	}
}
