package ai

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type CatalogModel struct {
	Slug         string
	Searchable   bool
	Priority     uint64
	DaybreakBlue bool
}

func ParseCodexModels(body []byte) ([]CatalogModel, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	var rows []json.RawMessage
	modelsJSON, ok := root["models"]
	if !ok || string(modelsJSON) == "null" || json.Unmarshal(modelsJSON, &rows) != nil {
		return nil, fmt.Errorf("invalid Codex model catalog")
	}
	out := make([]CatalogModel, 0, len(rows))
	for _, raw := range rows {
		var row map[string]json.RawMessage
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		var slug, visibility string
		var search bool
		if json.Unmarshal(row["slug"], &slug) != nil || slug == "" {
			continue
		}
		_ = json.Unmarshal(row["visibility"], &visibility)
		_ = json.Unmarshal(row["supports_search_tool"], &search)
		m := CatalogModel{Slug: slug, Searchable: visibility == "list" && search, Priority: ^uint64(0)}
		_ = json.Unmarshal(row["priority"], &m.Priority)
		var access map[string]json.RawMessage
		_ = json.Unmarshal(row["available_access_programs"], &access)
		var programs []string
		_ = json.Unmarshal(access["cyber"], &programs)
		for _, x := range programs {
			if x == "daybreak_blue" {
				m.DaybreakBlue = true
			}
		}
		out = append(out, m)
	}
	return out, nil
}
func ApplyDaybreak(body map[string]any, enabled bool) {
	if enabled {
		body["access_programs"] = map[string]string{"cyber": "daybreak_blue"}
	}
}

const CodexModelsURL = "https://chatgpt.com/backend-api/codex/models?client_version=0.170.0"
const MaxCodexCatalogBytes = 2 * 1024 * 1024

type codexCatalogCache struct {
	identity [32]byte
	expires  time.Time
	models   []CatalogModel
	err      error
}

var codexCatalogRevision atomic.Uint64

// CodexCatalogRevision changes whenever the process refreshes the Codex catalog.
func CodexCatalogRevision() uint64 { return codexCatalogRevision.Load() }

var codexCatalog struct {
	sync.Mutex
	entry *codexCatalogCache
}

func FetchCodexModels(ctx context.Context, account, token string) ([]CatalogModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, CodexModelsURL, nil)
	if err != nil {
		return nil, err
	}
	for _, header := range BuildSSEHeaders(nil, nil, account, token, nil) {
		req.Header.Set(header[0], header[1])
	}
	req.Header.Set("accept", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Could not reach the ChatGPT model catalog")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("ChatGPT model catalog returned HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxCodexCatalogBytes+1))
	if err != nil {
		return nil, fmt.Errorf("Interrupted ChatGPT model catalog")
	}
	if len(body) > MaxCodexCatalogBytes {
		return nil, fmt.Errorf("ChatGPT model catalog too large")
	}
	return ParseCodexModels(body)
}
func CodexModels(ctx context.Context, account, token string) ([]CatalogModel, error) {
	identity := sha256.Sum256([]byte(token))
	codexCatalog.Lock()
	defer codexCatalog.Unlock()
	now := time.Now()
	if entry := codexCatalog.entry; entry != nil && entry.identity == identity && now.Before(entry.expires) {
		return append([]CatalogModel(nil), entry.models...), entry.err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	models, err := FetchCodexModels(requestCtx, account, token)
	cancel()
	if requestCtx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("ChatGPT model catalog timed out")
	}
	ttl := 5 * time.Minute
	if err != nil {
		ttl = 30 * time.Second
	}
	codexCatalog.entry = &codexCatalogCache{identity: identity, expires: now.Add(ttl), models: models, err: err}
	codexCatalogRevision.Add(1)
	return append([]CatalogModel(nil), models...), err
}
func SearchableCodexModels(ctx context.Context, account, token string) ([]CatalogModel, error) {
	models, err := CodexModels(ctx, account, token)
	if err != nil {
		return nil, err
	}
	out := models[:0]
	for _, model := range models {
		if model.Searchable {
			out = append(out, model)
		}
	}
	return out, nil
}
func ApplyDaybreakToRawJSON(body []byte, enabled bool) ([]byte, error) {
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		return nil, err
	}
	ApplyDaybreak(value, enabled)
	return json.Marshal(value)
}
func CodexCatalogIdentity(token string) string {
	sum := sha256.Sum256([]byte(token))
	return strings.ToLower(fmt.Sprintf("%x", sum))
}
