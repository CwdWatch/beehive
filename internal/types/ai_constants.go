package types

const (
	KnownApiOpenaiCompletions     KnownApi      = "openai-completions"
	KnownApiMistralConversations  KnownApi      = "mistral-conversations"
	KnownApiOpenaiResponses       KnownApi      = "openai-responses"
	KnownApiAzureOpenaiResponses  KnownApi      = "azure-openai-responses"
	KnownApiOpenaiCodexResponses  KnownApi      = "openai-codex-responses"
	KnownApiAnthropicMessages     KnownApi      = "anthropic-messages"
	KnownApiBedrockConverseStream KnownApi      = "bedrock-converse-stream"
	KnownApiGoogleGenerativeAi    KnownApi      = "google-generative-ai"
	KnownApiGoogleVertex          KnownApi      = "google-vertex"
	KnownProviderAmazonBedrock    KnownProvider = "amazon-bedrock"
	KnownProviderAnthropic        KnownProvider = "anthropic"
	KnownProviderGoogle           KnownProvider = "google"
	KnownProviderGoogleVertex     KnownProvider = "google-vertex"
	KnownProviderOpenai           KnownProvider = "openai"
	KnownProviderDeepseek         KnownProvider = "deepseek"
	KnownProviderOpenrouter       KnownProvider = "openrouter"
	KnownProviderXai              KnownProvider = "xai"
	KnownProviderMistral          KnownProvider = "mistral"
)
