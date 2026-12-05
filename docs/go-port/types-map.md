# Go types mapping

Names use Rust item names converted to Go PascalCase; snake_case functions become PascalCase. This list records exceptions to that rule and representations.

- `JsonMap`: `OrderedObject` (ordered keys, raw JSON values; unknown fields retained).
- `JsNumber`: `float64`-backed number; integral values serialize without `.0`.
- `Api`, `Provider`: `string` aliases (`API`, `Provider`).
- `ThinkingLevelMap`: `map[ModelThinkingLevel]*string`.
- `WorkerPidMap`: `map[int64][]WorkerPidSighting`.
- `AcceptFuture`: omitted (Go uses synchronous/context-aware interfaces).
- `SessionSlashCommandNames`: slice/array constant.

Enums serialize as Rust serde strings for unit enums; tagged enums use explicit tag/content JSON structs and custom marshal/unmarshal; untagged enums use ordered raw JSON plus shape dispatch. Flattened `rest` fields are `OrderedObject` and merge unknown fields on serialization. Field names follow serde rename rules (camelCase/snake_case); optional fields use pointers and `omitempty` where serde skips absent values.


Current implementation notes: `UserContent` is represented as a tagged-by-fields Go struct (`Text` or `Blocks`). AI messages/content and stream events have custom tagged/untagged codecs. Session JSONL entries and daemon command/outbound/worker unions use raw-preserving codecs with tag and required-field validation; unknown fields remain round-trippable. Flattened `rest` fields are merged by the codecs that need them, and ordered JSON helpers preserve source key order. `OpenRouterSort`, `NumOrString`, `OpenRouterThreshold`, and `ModelCompat` implement transparent/untagged codecs.
