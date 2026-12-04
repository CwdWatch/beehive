# AI provider contract

Package `internal/ai` owns dispatch and shared provider types. Provider implementations are structs in this package and implement:

```go
type Provider interface {
    API() string
    Stream(ctx context.Context, model Model, input Context, options *StreamOptions) *AssistantMessageEventStream
    StreamSimple(ctx context.Context, model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream
}
```

`Model` and `Context` are aliases/re-exports of `internal/types` AI types; `StreamOptions` and `SimpleStreamOptions` are shared ai-owned option structs. Register implementations with `RegisterAPIProvider(provider, sourceID)`; dispatch uses `Stream`/`Complete` and their simple variants. Implementations return the event stream and may emit the terminal error event per existing Rust behavior.
