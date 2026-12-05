# Go-port integration notes

RLM child integration points intentionally left to the engine wiring pass.

- `AgentSessionEngine.SetModelRegistry(registry *core.ModelRegistry)`: after assigning `e.modelRegistry`, call `e.children.SetModelPolicy(registry, childModelPolicy)`. Do not pass `e.modelSelectionPolicy()` for a root engine: it intentionally returns unrestricted at `rlmDepth == 0`; child spawning must use the global `allowedModels` policy (`LoadGlobalModelAllowlist`) regardless of parent depth. Refresh the setter when the global policy changes.
- `AgentSessionEngine.NewAgentSessionEngine(config AgentEngineConfig)`: after constructing `engine.children`, initialize its model policy once the registry and global child policy are available.
- Core-session factory callback installed by `AgentSessionEngine.SetCoreSessionFactory(resolve, build)`: pass `e.children` as the `RlmSubagentHost` in the core session-engine configuration. No daemon call site currently mentions `RlmSubagentHost`.
- Parent usage wiring: call `children.SetUsageSink(sink)` with a `ChildUsageSink` (`Record(RLMChildUsageReport) bool`). The engine needs an adapter from its core child-usage attribution store to this daemon report contract; after child usage rows are observed, call `children.ObserveChildUsage(childID, rows, sink, reportID)`.
- Semantic-edge wiring: call `children.SetSemanticEdges(recorder)` with the parent session's `*core.SemanticEdgeRecorder`. Child return/cancel paths must use `RecordChildReturned(childSessionID, lastCommittedRequestID)` and `RecordChildCancelled(childSessionID, reason)`.
- Notice delivery: `core.CreateRlmChildTerminalNotice` and `core.CreateRlmChildFailureMessage` already construct `types.CustomMessage`; the engine still needs to route those messages into the parent session/inbox. The child host has no parent custom-message append callback today.
