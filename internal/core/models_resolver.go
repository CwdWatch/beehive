package core

func DefaultModelPerProvider(provider string) *string {
	var model string
	switch provider {
	case "amazon-bedrock":
		model = "us.anthropic.claude-opus-4-6-v1"
	case "anthropic":
		model = "claude-opus-4-7"
	case "openai", "azure-openai-responses", "github-copilot":
		model = "gpt-5.4"
	case "openai-codex":
		model = "gpt-5.5"
	case "deepseek":
		model = "deepseek-v4-pro"
	case "google", "google-vertex":
		model = "gemini-3.1-pro-preview"
	case "openrouter":
		model = "moonshotai/kimi-k2.6"
	case "orcarouter":
		model = "anthropic/claude-sonnet-4.6"
	case "vercel-ai-gateway":
		model = "zai/glm-5.1"
	case "xai":
		model = "grok-4.20-0309-reasoning"
	case "groq":
		model = "openai/gpt-oss-120b"
	case "cerebras":
		model = "gpt-oss-120b"
	case "zai":
		model = "glm-5.3"
	case "mistral":
		model = "devstral-medium-latest"
	case "minimax", "minimax-cn":
		model = "MiniMax-M2.7"
	case "moonshotai", "moonshotai-cn", "opencode", "opencode-go":
		model = "kimi-k2.6"
	case "huggingface":
		model = "moonshotai/Kimi-K2.6"
	case "fireworks":
		model = "accounts/fireworks/models/kimi-k2p6"
	case "kimi-coding":
		model = "kimi-for-coding"
	case "cloudflare-workers-ai":
		model = "@cf/moonshotai/kimi-k2.6"
	case "cloudflare-ai-gateway":
		model = "claude-sonnet-4.5"
	case "xiaomi", "xiaomi-token-plan-cn", "xiaomi-token-plan-ams", "xiaomi-token-plan-sgp":
		model = "mimo-v2.5-pro"
	default:
		return nil
	}
	return &model
}
