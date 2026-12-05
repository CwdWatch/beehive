package ai

import (
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func TestBuildGoogleVertexStreamURL(t *testing.T) {
	tests := []struct{ name, base, project, location, want string }{{"versioned custom", "https://vertex.example/v1beta1", "", "", "https://vertex.example/v1beta1/v1/models/gemini-2.5-pro:streamGenerateContent?alt=sse"}, {"unversioned custom", "https://vertex.example/custom/", "", "", "https://vertex.example/custom/v1/models/gemini-2.5-pro:streamGenerateContent?alt=sse"}, {"project endpoint", "", "project-a", "us-central1", "https://aiplatform.googleapis.com/v1/projects/project-a/locations/us-central1/publishers/google/models/gemini-2.5-pro:streamGenerateContent?alt=sse"}}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			model := Model{ID: "gemini-2.5-pro", BaseURL: test.base}
			options := GoogleVertexOptions{}
			if test.project != "" {
				options.Project = &test.project
			}
			if test.location != "" {
				options.Location = &test.location
			}
			got, err := buildGoogleVertexStreamURL(model, options)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("URL = %q, want %q", got, test.want)
			}
		})
	}
}

func TestGoogleVertexCredentialResolution(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_API_KEY", "env-key")
	if got := resolveGoogleVertexAPIKey(GoogleVertexOptions{}); got == nil || *got != "env-key" {
		t.Fatalf("API key = %v", got)
	}
	placeholder := " <placeholder> "
	if got := resolveGoogleVertexAPIKey(GoogleVertexOptions{Base: StreamOptions{APIKey: &placeholder}}); got != nil {
		t.Fatalf("placeholder key = %v", *got)
	}
	t.Setenv("GOOGLE_OAUTH_ACCESS_TOKEN", " token ")
	if got, err := resolveGoogleVertexADCToken(); err != nil || got != "token" {
		t.Fatalf("ADC token = %q, %v", got, err)
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "project-from-env")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "location-from-env")
	if got, err := resolveGoogleVertexProject(GoogleVertexOptions{}); err != nil || got != "project-from-env" {
		t.Fatalf("project = %q, %v", got, err)
	}
	if got, err := resolveGoogleVertexLocation(GoogleVertexOptions{}); err != nil || got != "location-from-env" {
		t.Fatalf("location = %q, %v", got, err)
	}
	_ = types.ThinkingLevelOff
}
