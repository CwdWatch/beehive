package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"sort"
)

type fallbackModel struct {
	provider, id, name, api, baseURL     string
	reasoning                            bool
	input, output, cacheRead, cacheWrite float64
	contextWindow, maxTokens             uint64
	inputs                               []types.ModelInput
	thinking                             map[types.ModelThinkingLevel]*string
	headers                              map[string]string
	featured                             *bool
	compat                               map[string]json.RawMessage
}

var fallbackModels = []fallbackModel{
	{"amazon-bedrock", "amazon.nova-2-lite-v1:0", "Nova 2 Lite", "bedrock-converse-stream", "https://bedrock-runtime.us-east-1.amazonaws.com", true, 0.33, 2.75, 0.0, 0.0, 128000, 4096, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"amazon-bedrock", "au.anthropic.claude-haiku-4-5-20251001-v1:0", "Claude Haiku 4.5 (AU)", "bedrock-converse-stream", "https://bedrock-runtime.ap-southeast-2.amazonaws.com", true, 1.0, 5.0, 0.1, 1.25, 200000, 64000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"amazon-bedrock", "eu.anthropic.claude-fable-5", "Claude Fable 5 (EU)", "bedrock-converse-stream", "https://bedrock-runtime.eu-central-1.amazonaws.com", true, 11.0, 55.0, 1.1, 13.75, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"amazon-bedrock", "jp.anthropic.claude-haiku-4-5-20251001-v1:0", "Claude Haiku 4.5 (JP)", "bedrock-converse-stream", "https://bedrock-runtime.ap-northeast-1.amazonaws.com", true, 1.0, 5.0, 0.1, 1.25, 200000, 64000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"anthropic", "claude-fable-5", "Claude Fable 5", "anthropic-messages", "https://api.anthropic.com", true, 10.0, 50.0, 1.0, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"azure-openai-responses", "gpt-4", "GPT-4", "azure-openai-responses", "", false, 30.0, 60.0, 0.0, 0.0, 8192, 8192, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"cerebras", "gemma-4-31b", "Gemma 4 31B IT", "openai-completions", "https://api.cerebras.ai/v1", true, 0.99, 1.49, 0.0, 0.0, 131072, 40960, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"cloudflare-ai-gateway", "claude-fable-5", "Claude Fable 5", "anthropic-messages", "https://gateway.ai.cloudflare.com/v1/{CLOUDFLARE_ACCOUNT_ID}/{CLOUDFLARE_GATEWAY_ID}/anthropic", true, 10.0, 50.0, 1.0, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"cloudflare-ai-gateway", "gpt-4.1", "GPT-4.1", "openai-responses", "https://gateway.ai.cloudflare.com/v1/{CLOUDFLARE_ACCOUNT_ID}/{CLOUDFLARE_GATEWAY_ID}/openai", false, 2.0, 8.0, 0.5, 0.0, 1047576, 32768, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"cloudflare-workers-ai", "@cf/deepseek-ai/deepseek-v4-flash-0731", "DeepSeek V4 Flash 0731", "openai-completions", "https://api.cloudflare.com/client/v4/accounts/{CLOUDFLARE_ACCOUNT_ID}/ai/v1", true, 0.44, 1.32, 0.014, 0.0, 1310720, 1048576, []types.ModelInput{types.ModelInputText}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: nil, types.ThinkingLevelMedium: nil, types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: ptrString("max"), types.ThinkingLevelMax: nil}, nil, nil, map[string]json.RawMessage{"requiresReasoningContentOnAssistantMessages": json.RawMessage("\"true\""), "thinkingFormat": json.RawMessage("\"deepseek\""), "sendSessionAffinityHeaders": json.RawMessage("\"true\"")}},
	{"deepseek", "deepseek-v4-flash", "DeepSeek V4 Flash", "openai-completions", "https://api.deepseek.com", true, 0.14, 0.28, 0.0028, 0.0, 1000000, 384000, []types.ModelInput{types.ModelInputText}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: nil, types.ThinkingLevelMedium: nil, types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: ptrString("max"), types.ThinkingLevelMax: nil}, nil, nil, map[string]json.RawMessage{"requiresReasoningContentOnAssistantMessages": json.RawMessage("\"true\""), "thinkingFormat": json.RawMessage("\"deepseek\"")}},
	{"fireworks", "accounts/fireworks/models/deepseek-v4-flash-0731", "DeepSeek V4 Flash 0731", "anthropic-messages", "https://api.fireworks.ai/inference", true, 0.22, 0.66, 0.007, 0.0, 1000000, 384000, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"github-copilot", "claude-fable-5", "Claude Fable 5", "anthropic-messages", "https://api.individual.githubcopilot.com", true, 10.0, 50.0, 1.0, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, map[string]string{"User-Agent": "GitHubCopilotChat/0.48.1", "Editor-Version": "vscode/1.136.1", "Editor-Plugin-Version": "copilot-chat/0.48.1", "Copilot-Integration-Id": "vscode-chat"}, nil, nil},
	{"github-copilot", "gemini-3.5-flash", "Gemini 3.5 Flash", "openai-completions", "https://api.individual.githubcopilot.com", true, 1.5, 9.0, 0.15, 0.0, 200000, 64000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, map[string]string{"User-Agent": "GitHubCopilotChat/0.48.1", "Editor-Version": "vscode/1.136.1", "Editor-Plugin-Version": "copilot-chat/0.48.1", "Copilot-Integration-Id": "vscode-chat"}, nil, map[string]json.RawMessage{"supportsStore": json.RawMessage("\"false\""), "supportsDeveloperRole": json.RawMessage("\"false\""), "supportsReasoningEffort": json.RawMessage("\"false\"")}},
	{"github-copilot", "gpt-5-mini", "GPT-5 Mini", "openai-responses", "https://api.individual.githubcopilot.com", true, 0.25, 2.0, 0.025, 0.0, 264000, 64000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil}, map[string]string{"User-Agent": "GitHubCopilotChat/0.48.1", "Editor-Version": "vscode/1.136.1", "Editor-Plugin-Version": "copilot-chat/0.48.1", "Copilot-Integration-Id": "vscode-chat"}, nil, nil},
	{"google", "gemini-2.5-flash", "Gemini 2.5 Flash", "google-generative-ai", "https://generativelanguage.googleapis.com/v1beta", true, 0.3, 2.5, 0.03, 0.0, 1048576, 65536, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"google-vertex", "gemini-1.5-flash", "Gemini 1.5 Flash (Vertex)", "google-vertex", "https://{location}-aiplatform.googleapis.com", false, 0.075, 0.3, 0.01875, 0.0, 1000000, 8192, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"groq", "llama-3.1-8b-instant", "Llama 3.1 8B", "openai-completions", "https://api.groq.com/openai/v1", false, 0.05, 0.08, 0.0, 0.0, 131072, 131072, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"huggingface", "deepseek-ai/DeepSeek-R1", "DeepSeek-R1", "openai-completions", "https://router.huggingface.co/v1", true, 0.7, 2.5, 0.0, 0.0, 64000, 32768, []types.ModelInput{types.ModelInputText}, nil, nil, nil, map[string]json.RawMessage{"supportsDeveloperRole": json.RawMessage("\"false\"")}},
	{"kimi-coding", "k3", "Kimi K3", "anthropic-messages", "https://api.kimi.com/coding", true, 0.0, 0.0, 0.0, 0.0, 1048576, 131072, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: nil, types.ThinkingLevelMedium: nil, types.ThinkingLevelHigh: nil, types.ThinkingLevelXhigh: nil, types.ThinkingLevelMax: ptrString("max")}, map[string]string{"User-Agent": "KimiCLI/1.5"}, nil, nil},
	{"minimax", "MiniMax-M2.7", "MiniMax-M2.7", "anthropic-messages", "https://api.minimax.io/anthropic", true, 0.3, 1.2, 0.06, 0.375, 204800, 131072, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"minimax-cn", "MiniMax-M2.7", "MiniMax-M2.7", "anthropic-messages", "https://api.minimaxi.com/anthropic", true, 0.3, 1.2, 0.06, 0.375, 204800, 131072, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"mistral", "codestral-latest", "Codestral (latest)", "mistral-conversations", "https://api.mistral.ai", false, 0.3, 0.9, 0.0, 0.0, 256000, 4096, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"moonshotai", "kimi-k2-0711-preview", "Kimi K2 0711", "openai-completions", "https://api.moonshot.ai/v1", false, 0.6, 2.5, 0.15, 0.0, 131072, 16384, []types.ModelInput{types.ModelInputText}, nil, nil, nil, map[string]json.RawMessage{"supportsStore": json.RawMessage("\"false\""), "supportsDeveloperRole": json.RawMessage("\"false\""), "supportsReasoningEffort": json.RawMessage("\"false\""), "maxTokensField": json.RawMessage("\"maxtokens)\""), "supportsStrictMode": json.RawMessage("\"false\"")}},
	{"moonshotai-cn", "kimi-k2-0711-preview", "Kimi K2 0711", "openai-completions", "https://api.moonshot.cn/v1", false, 0.6, 2.5, 0.15, 0.0, 131072, 16384, []types.ModelInput{types.ModelInputText}, nil, nil, nil, map[string]json.RawMessage{"supportsStore": json.RawMessage("\"false\""), "supportsDeveloperRole": json.RawMessage("\"false\""), "supportsReasoningEffort": json.RawMessage("\"false\""), "maxTokensField": json.RawMessage("\"maxtokens)\""), "supportsStrictMode": json.RawMessage("\"false\"")}},
	{"openai", "gpt-4", "GPT-4", "openai-responses", "https://api.openai.com/v1", false, 30.0, 60.0, 0.0, 0.0, 8192, 8192, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"openai", "gpt-6.1-terra", "GPT-6.1 Terra", "openai-responses", "https://api.openai.com/v1", true, 1.0, 5.0, 0.05, 1.25, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"openai", "gpt-6.2-astra", "GPT-6.2 Astra", "openai-responses", "https://api.openai.com/v1", true, 8.0, 40.0, 0.4, 10.0, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"openai", "gpt-6.2-sol", "GPT-6.2 Sol", "openai-responses", "https://api.openai.com/v1", true, 2.0, 10.0, 0.1, 2.5, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"openai-codex", "gpt-5.1", "GPT-5.1", "openai-codex-responses", "https://chatgpt.com/backend-api", true, 1.25, 10.0, 0.125, 0.0, 272000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"opencode", "big-pickle", "Big Pickle", "openai-completions", "https://opencode.ai/zen/v1", true, 0.0, 0.0, 0.0, 0.0, 200000, 32000, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"opencode", "claude-fable-5", "Claude Fable 5", "anthropic-messages", "https://opencode.ai/zen", true, 10.0, 50.0, 1.0, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"opencode", "gemini-3-flash", "Gemini 3 Flash", "google-generative-ai", "https://opencode.ai/zen/v1", true, 0.5, 3.0, 0.05, 0.0, 1048576, 65536, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil}, nil, nil, nil},
	{"opencode", "gpt-5", "GPT-5", "openai-responses", "https://opencode.ai/zen/v1", true, 1.07, 8.5, 0.107, 0.0, 400000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil}, nil, nil, nil},
	{"opencode-go", "deepseek-v4-flash", "DeepSeek V4 Flash", "openai-completions", "https://opencode.ai/zen/go/v1", true, 0.22, 0.66, 0.007, 0.0, 1000000, 384000, []types.ModelInput{types.ModelInputText}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: nil, types.ThinkingLevelMedium: nil, types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: ptrString("max"), types.ThinkingLevelMax: nil}, nil, nil, map[string]json.RawMessage{"requiresReasoningContentOnAssistantMessages": json.RawMessage("\"true\""), "thinkingFormat": json.RawMessage("\"deepseek\"")}},
	{"opencode-go", "gpt-5.6-luna", "GPT-5.6 Luna", "openai-responses", "https://opencode.ai/zen/go/v1", true, 0.2, 1.2, 0.02, 0.25, 1050000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"opencode-go", "minimax-m3", "MiniMax-M3", "anthropic-messages", "https://opencode.ai/zen/go", true, 0.3, 1.2, 0.06, 0.0, 1000000, 131072, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"openrouter", "~anthropic/claude-fable-latest", "Anthropic: Claude Fable Latest", "openai-completions", "https://openrouter.ai/api/v1", true, 10.0, 50.0, 0.25, 12.5, 1000000, 128000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: ptrString("low"), types.ThinkingLevelMedium: ptrString("medium"), types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: ptrString("xhigh"), types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"orcarouter", "anthropic/claude-sonnet-4.6", "Anthropic: Claude Sonnet 4.6", "openai-completions", "https://api.orcarouter.ai/v1", true, 3.0, 15.0, 0.3, 0.0, 1000000, 64000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, map[types.ModelThinkingLevel]*string{types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: ptrString("low"), types.ThinkingLevelMedium: ptrString("medium"), types.ThinkingLevelHigh: ptrString("high"), types.ThinkingLevelXhigh: nil, types.ThinkingLevelMax: ptrString("max")}, nil, nil, nil},
	{"vercel-ai-gateway", "alibaba/qwen-3-14b", "Qwen3-14B", "anthropic-messages", "https://ai-gateway.vercel.sh", true, 0.12, 0.24, 0.0, 0.0, 40960, 16384, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"xai", "grok-4.20-0309-non-reasoning", "Grok 4.20 (Non-Reasoning)", "openai-completions", "https://api.x.ai/v1", false, 1.25, 2.5, 0.2, 0.0, 1000000, 30000, []types.ModelInput{types.ModelInputText, types.ModelInputImage}, nil, nil, nil, nil},
	{"xiaomi", "mimo-v2-flash", "MiMo-V2-Flash", "anthropic-messages", "https://api.xiaomimimo.com/anthropic", true, 0.14, 0.28, 0.0028, 0.0, 262144, 65536, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"xiaomi-token-plan-ams", "mimo-v2-flash", "MiMo-V2-Flash", "anthropic-messages", "https://token-plan-ams.xiaomimimo.com/anthropic", true, 0.14, 0.28, 0.0028, 0.0, 262144, 65536, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"xiaomi-token-plan-cn", "mimo-v2-flash", "MiMo-V2-Flash", "anthropic-messages", "https://token-plan-cn.xiaomimimo.com/anthropic", true, 0.14, 0.28, 0.0028, 0.0, 262144, 65536, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"xiaomi-token-plan-sgp", "mimo-v2-flash", "MiMo-V2-Flash", "anthropic-messages", "https://token-plan-sgp.xiaomimimo.com/anthropic", true, 0.14, 0.28, 0.0028, 0.0, 262144, 65536, []types.ModelInput{types.ModelInputText}, nil, nil, nil, nil},
	{"zai", "glm-4.7", "GLM-4.7", "openai-completions", "https://api.z.ai/api/coding/paas/v4", true, 0.0, 0.0, 0.0, 0.0, 204800, 131072, []types.ModelInput{types.ModelInputText}, nil, nil, nil, map[string]json.RawMessage{"supportsDeveloperRole": json.RawMessage("\"false\""), "thinkingFormat": json.RawMessage("\"zai\""), "zaiToolStream": json.RawMessage("\"true\"")}},
}

func ptrString(s string) *string { return &s }
func ptrBool(b bool) *bool       { return &b }

var generatedModelCatalog = makeModelCatalog()

func makeModelCatalog() map[string]map[string]*types.Model {
	out := map[string]map[string]*types.Model{}
	for _, r := range fallbackModels {
		m := &types.Model{ID: r.id, Name: r.name, Api: r.api, Provider: r.provider, BaseURL: r.baseURL, Reasoning: r.reasoning, Input: r.inputs, Cost: types.ModelCost{Input: r.input, Output: r.output, CacheRead: r.cacheRead, CacheWrite: r.cacheWrite}, ContextWindow: r.contextWindow, MaxTokens: r.maxTokens, ThinkingLevelMap: r.thinking, Headers: r.headers, Featured: r.featured}
		if len(r.compat) > 0 {
			o := types.NewOrderedObject()
			for k, v := range r.compat {
				o.Set(k, v)
			}
			m.Compat = &types.ModelCompat{Raw: o}
		}
		if out[r.provider] == nil {
			out[r.provider] = map[string]*types.Model{}
		}
		out[r.provider][r.id] = m
	}
	return out
}
func GetModel(provider, modelID string) *types.Model { return generatedModelCatalog[provider][modelID] }
func GetModels(provider string) []*types.Model {
	m := generatedModelCatalog[provider]
	out := make([]*types.Model, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func GetProviders() []string {
	out := make([]string, 0, len(generatedModelCatalog))
	for p := range generatedModelCatalog {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
