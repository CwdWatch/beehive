package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

const testAuxiliaryModels = `{"providers":{"testaux":{"baseUrl":"http://localhost:9","apiKey":"aux-key","api":"openai-completions","models":[{"id":"aux-model","name":"Aux Model","contextWindow":128000,"maxTokens":100}]}}}`

func auxiliaryTestContext(t *testing.T, settings, models string) AuxiliaryModelContext {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	return AuxiliaryModelContext{Cwd: dir, AgentDir: dir}
}
func TestResolveAuxiliaryModelRoutesAuthenticatedCustomModel(t *testing.T) {
	ctx := auxiliaryTestContext(t, `{"auxiliaryModel":"testaux/aux-model","allowedModels":["testaux/aux-model"]}`, testAuxiliaryModels)
	session := types.Model{ID: "session", Provider: "session-provider", ContextWindow: 64000}
	r := ResolveAuxiliaryModel(ctx, "compaction", session, nil, nil)
	if r.Model.Provider != "testaux" || r.Model.ID != "aux-model" || r.APIKey == nil || *r.APIKey != "aux-key" {
		t.Fatalf("resolved target %#v", r)
	}
}
func TestResolveAuxiliaryModelUsesRegistryRequestAuth(t *testing.T) {
	t.Setenv("BEEHIVE_TEST_AUX_KEY", "fixture-key")
	models := strings.Replace(testAuxiliaryModels, `"apiKey":"aux-key"`, `"apiKey":"BEEHIVE_TEST_AUX_KEY","authHeader":true`, 1)
	ctx := auxiliaryTestContext(t, `{"auxiliaryModel":"testaux/aux-model"}`, models)
	r := ResolveAuxiliaryModel(ctx, "compaction", types.Model{ID: "session"}, nil, nil)
	if r.Model.ID != "aux-model" || r.APIKey == nil || *r.APIKey != "fixture-key" || r.Headers["Authorization"] != "Bearer fixture-key" {
		t.Fatal("auxiliary model did not use the registry's resolved request auth")
	}
}

func TestResolveAuxiliaryModelFallbackConditions(t *testing.T) {
	session := types.Model{ID: "session", Provider: "session-provider", ContextWindow: 64000}
	tests := []struct {
		name, settings string
		required       *uint64
	}{
		{"unknown selector", `{"auxiliaryModel":"missing/model"}`, nil},
		{"allowlist refusal", `{"auxiliaryModel":"testaux/aux-model","allowedModels":["other/model"]}`, nil},
		{"too small window", `{"auxiliaryModel":"testaux/aux-model"}`, ptrU64(128001)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := auxiliaryTestContext(t, tt.settings, testAuxiliaryModels)
			r := ResolveAuxiliaryModel(ctx, "compaction", session, nil, tt.required)
			if r.Model.ID != session.ID {
				t.Fatalf("expected session fallback, got %s/%s", r.Model.Provider, r.Model.ID)
			}
		})
	}
}
func TestSessionFallbackKeepsSessionKeyAndMergedHeaders(t *testing.T) {
	models := `{"providers":{"session-provider":{"baseUrl":"http://localhost:9","apiKey":"configured","api":"openai-completions","headers":{"X-Route":"route-1"},"models":[{"id":"session","name":"Session"}]}}}`
	ctx := auxiliaryTestContext(t, `{}`, models)
	session := types.Model{ID: "session", Provider: "session-provider", Headers: map[string]string{"X-Model": "model"}}
	key := "session-override"
	r := SessionFallbackWithHeaders(ctx, session, &key)
	if r.APIKey == nil || *r.APIKey != key {
		t.Fatalf("fallback key: %v", r.APIKey)
	}
	if r.Headers["X-Route"] != "route-1" || r.Headers["X-Model"] != "model" {
		t.Fatalf("merged headers: %#v", r.Headers)
	}
}
