package ai

import "sync"

// Provider serves one model API and emits assistant message events.
type Provider interface {
	API() string
	Stream(model Model, context Context, options *StreamOptions) *AssistantMessageEventStream
	StreamSimple(model Model, context Context, options *SimpleStreamOptions) *AssistantMessageEventStream
}

type registeredProvider struct {
	provider Provider
	sourceID string
}

var providers = struct {
	sync.RWMutex
	entries map[string]registeredProvider
}{entries: make(map[string]registeredProvider)}

func RegisterAPIProvider(provider Provider, sourceID string) {
	providers.Lock()
	defer providers.Unlock()
	providers.entries[provider.API()] = registeredProvider{provider, sourceID}
}
func GetAPIProvider(api string) Provider {
	providers.RLock()
	defer providers.RUnlock()
	return providers.entries[api].provider
}
func GetAPIProviders() []Provider {
	providers.RLock()
	defer providers.RUnlock()
	out := make([]Provider, 0, len(providers.entries))
	for _, e := range providers.entries {
		out = append(out, e.provider)
	}
	return out
}
func UnregisterAPIProviders(sourceID string) {
	providers.Lock()
	defer providers.Unlock()
	for k, e := range providers.entries {
		if e.sourceID == sourceID {
			delete(providers.entries, k)
		}
	}
}
func ClearAPIProviders() {
	providers.Lock()
	defer providers.Unlock()
	providers.entries = make(map[string]registeredProvider)
}

var builtinRegistryOnce sync.Once

func RegisterBuiltinAPIProviders() {
	RegisterAPIProvider(MistralConversationsProvider{}, "builtin")
	RegisterAPIProvider(BedrockConverseStreamProvider{}, "builtin")
	RegisterAPIProvider(GoogleGenerativeAIProvider{}, "builtin")
	RegisterAPIProvider(GoogleVertexProvider{}, "builtin")
	RegisterAPIProvider(AnthropicMessagesProvider{}, "builtin")
	RegisterAPIProvider(AzureOpenAIResponsesProvider{}, "builtin")
	RegisterAPIProvider(OpenAICodexResponsesProvider{}, "builtin")
}
func EnsureBuiltins()    { builtinRegistryOnce.Do(RegisterBuiltinAPIProviders) }
func ResetAPIProviders() { ClearAPIProviders(); RegisterBuiltinAPIProviders() }
