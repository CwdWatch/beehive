package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/web"
)

type noPromptFlowUI struct {
	web.FlowUI
	t *testing.T
}

func (ui noPromptFlowUI) Prompt(context.Context, string, web.PromptInput) (*string, error) {
	ui.t.Error("unknown service must not prompt")
	return nil, nil
}

func TestWebMcpPasteRejectsUnknownServiceBeforePrompt(t *testing.T) {
	cwd, agentDir := t.TempDir(), t.TempDir()
	got := NewCliWebHost(cwd, agentDir).runFlow(context.Background(), web.FlowRequest{Kind: "mcpPaste", Server: "no-such-service"}, noPromptFlowUI{t: t})
	want := web.FlowOutcome{Kind: "error", Message: "no-such-service is not a resolved MCP service."}
	if got != want {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	if _, ok := core.NewFileAuthStorage(agentDir, core.NoOAuth{}).GetAll().Credential("mcp:no-such-service"); ok {
		t.Fatal("unexpected credential for unknown service")
	}
}

func TestCliWebHostLoginURLPreservesExistingQuery(t *testing.T) {
	h := NewCliWebHost("/work", "/agent")
	got := h.LoginURL("https://example.test/login?keep=1", "provider")
	if got != "https://example.test/login?flow=provider&keep=1" {
		t.Fatalf("LoginURL() = %q", got)
	}
}

func TestCliWebHostMcpOAuthConfigUsesGlobalSettings(t *testing.T) {
	cwd, agentDir := t.TempDir(), t.TempDir()
	global := `{"mcpServers":{"custom":{"type":"http","url":"https://global.example.test","clientId":"global"}}}`
	project := `{"mcpServers":{"custom":{"type":"http","url":"https://project.example.test","clientId":"project"}}}`
	if err := os.MkdirAll(filepath.Join(cwd, ".beehive"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(global), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".beehive", "settings.json"), []byte(project), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := NewCliWebHost(cwd, agentDir).mcpOAuthConfig("custom")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://global.example.test" || got.ClientID == nil || *got.ClientID != "global" {
		t.Fatalf("config=%+v", got)
	}
}

func TestWebGlobalPromptEdit(t *testing.T) {
	host := NewCliWebHost(t.TempDir(), t.TempDir())
	router := web.Router(web.WebOptions{Token: "test", AllowedHosts: []string{"example.com"}}, host)
	request := func(method, body string, status int, result any) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/harness", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d %s", method, body, w.Code, w.Body)
		}
		if result != nil {
			if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	var created, updated struct{ Entry core.HarnessEntry }
	request("POST", `{"title":"Style","content":"Be brief"}`, 200, &created)
	first := created.Entry
	if first.ID == "" || first.Kind != core.RefinementKindPrompt || first.Scope == nil || *first.Scope != core.HarnessScopeGlobal || first.Version != 1 {
		t.Fatalf("created: %+v", first)
	}
	update := fmt.Sprintf(`{"id":%q,"version":1,"title":"Format","content":"Use lists"}`, first.ID)
	request("POST", update, 200, &updated)
	want := first
	want.Title, want.Content, want.Version = "Format", "Use lists", 2
	want.UpdatedAt = updated.Entry.UpdatedAt
	if !reflect.DeepEqual(updated.Entry, want) {
		t.Fatalf("updated: %+v, want %+v", updated.Entry, want)
	}
	for _, invalid := range []string{
		update,
		fmt.Sprintf(`{"id":%q,"title":"Format","content":"No version"}`, first.ID),
		`{"id":"missing","version":1,"title":"Format","content":"Missing"}`,
		`{"title":"Format","content":"   "}`,
		`{"scope":"local","title":"Format","content":"Wrong scope"}`,
	} {
		request("POST", invalid, 400, nil)
	}
	var listed struct{ Entries []core.HarnessEntry }
	request("GET", "", 200, &listed)
	if !reflect.DeepEqual(listed.Entries, []core.HarnessEntry{want}) {
		t.Fatalf("listed: %+v", listed.Entries)
	}
	body, err := json.Marshal(map[string]any{"entry": listed.Entries[0]})
	if err != nil {
		t.Fatal(err)
	}
	request("DELETE", string(body), 204, nil)
	request("GET", "", 200, &listed)
	if len(listed.Entries) != 0 {
		t.Fatalf("after delete: %+v", listed.Entries)
	}
}
