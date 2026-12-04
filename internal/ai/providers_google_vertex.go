package ai

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type GoogleVertexOptions struct {
	Base       StreamOptions
	ToolChoice *GoogleToolChoice
	Thinking   *GoogleThinking
	Project    *string
	Location   *string
}

func GoogleVertexOptionsFromBase(base StreamOptions) GoogleVertexOptions {
	return GoogleVertexOptions{Base: base}
}

const VertexAPIVersion = "v1"
const gcpVertexCredentialsMarker = "gcp-vertex-credentials"

func resolveGoogleVertexAPIKey(options GoogleVertexOptions) *string {
	var key string
	if options.Base.APIKey != nil {
		key = *options.Base.APIKey
	} else {
		key = os.Getenv("GOOGLE_CLOUD_API_KEY")
	}
	key = strings.TrimSpace(key)
	if key == "" || key == gcpVertexCredentialsMarker || strings.HasPrefix(key, "<") && strings.HasSuffix(key, ">") {
		return nil
	}
	return &key
}
func resolveGoogleVertexProject(options GoogleVertexOptions) (string, error) {
	if options.Project != nil {
		return *options.Project, nil
	}
	if v := os.Getenv("GOOGLE_CLOUD_PROJECT"); v != "" {
		return v, nil
	}
	if v := os.Getenv("GCLOUD_PROJECT"); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("Vertex AI requires a project ID. Set GOOGLE_CLOUD_PROJECT/GCLOUD_PROJECT or pass project in options.")
}
func resolveGoogleVertexLocation(options GoogleVertexOptions) (string, error) {
	if options.Location != nil {
		return *options.Location, nil
	}
	if v := os.Getenv("GOOGLE_CLOUD_LOCATION"); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("Vertex AI requires a location. Set GOOGLE_CLOUD_LOCATION or pass location in options.")
}
func resolveGoogleVertexADCToken() (string, error) {
	if v := strings.TrimSpace(os.Getenv("GOOGLE_OAUTH_ACCESS_TOKEN")); v != "" {
		return v, nil
	}
	out, err := exec.Command("gcloud", "auth", "print-access-token").Output()
	if err != nil {
		return "", fmt.Errorf("gcloud auth print-access-token failed: %w", err)
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("gcloud returned an empty access token")
	}
	return token, nil
}
func resolveGoogleVertexCustomBaseURL(base string) *string {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
