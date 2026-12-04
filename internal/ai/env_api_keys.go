package ai

import (
	"os"
	"path/filepath"
)

func GetAPIKeyEnvVars(provider string) []string {
	switch provider {
	case "github-copilot":
		return []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"}
	case "anthropic":
		return []string{"ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}
	case "openai":
		return []string{"OPENAI_API_KEY"}
	case "azure-openai-responses":
		return []string{"AZURE_OPENAI_API_KEY"}
	case "deepseek":
		return []string{"DEEPSEEK_API_KEY"}
	case "google":
		return []string{"GEMINI_API_KEY"}
	case "google-vertex":
		return []string{"GOOGLE_CLOUD_API_KEY"}
	case "groq":
		return []string{"GROQ_API_KEY"}
	case "cerebras":
		return []string{"CEREBRAS_API_KEY"}
	case "xai":
		return []string{"XAI_API_KEY"}
	case "openrouter":
		return []string{"OPENROUTER_API_KEY"}
	case "orcarouter":
		return []string{"ORCAROUTER_API_KEY"}
	case "vercel-ai-gateway":
		return []string{"AI_GATEWAY_API_KEY"}
	case "zai":
		return []string{"ZAI_API_KEY"}
	case "mistral":
		return []string{"MISTRAL_API_KEY"}
	case "minimax":
		return []string{"MINIMAX_API_KEY"}
	case "minimax-cn":
		return []string{"MINIMAX_CN_API_KEY"}
	case "moonshotai", "moonshotai-cn":
		return []string{"MOONSHOT_API_KEY"}
	case "huggingface":
		return []string{"HF_TOKEN"}
	case "fireworks":
		return []string{"FIREWORKS_API_KEY"}
	case "opencode", "opencode-go":
		return []string{"OPENCODE_API_KEY"}
	case "kimi-coding":
		return []string{"KIMI_API_KEY"}
	case "cloudflare-workers-ai", "cloudflare-ai-gateway":
		return []string{"CLOUDFLARE_API_KEY"}
	case "xiaomi":
		return []string{"XIAOMI_API_KEY"}
	case "xiaomi-token-plan-cn":
		return []string{"XIAOMI_TOKEN_PLAN_CN_API_KEY"}
	case "xiaomi-token-plan-ams":
		return []string{"XIAOMI_TOKEN_PLAN_AMS_API_KEY"}
	case "xiaomi-token-plan-sgp":
		return []string{"XIAOMI_TOKEN_PLAN_SGP_API_KEY"}
	default:
		return nil
	}
}
func FindEnvKeys(provider string) []string {
	vars := GetAPIKeyEnvVars(provider)
	found := []string{}
	for _, v := range vars {
		if os.Getenv(v) != "" {
			found = append(found, v)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return found
}
func GetEnvAPIKey(provider string) string {
	if keys := FindEnvKeys(provider); len(keys) > 0 {
		return os.Getenv(keys[0])
	}
	env := func(k string) bool { return os.Getenv(k) != "" }
	if provider == "google-vertex" {
		cred := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")
		if cred == "" {
			home, _ := os.UserHomeDir()
			cred = filepath.Join(home, ".config/gcloud/application_default_credentials.json")
		}
		_, err := os.Stat(cred)
		if err == nil && (env("GOOGLE_CLOUD_PROJECT") || env("GCLOUD_PROJECT")) && env("GOOGLE_CLOUD_LOCATION") {
			return "<authenticated>"
		}
	}
	if provider == "amazon-bedrock" && (env("AWS_PROFILE") || (env("AWS_ACCESS_KEY_ID") && env("AWS_SECRET_ACCESS_KEY")) || env("AWS_BEARER_TOKEN_BEDROCK") || env("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI") || env("AWS_CONTAINER_CREDENTIALS_FULL_URI") || env("AWS_WEB_IDENTITY_TOKEN_FILE")) {
		return "<authenticated>"
	}
	return ""
}
