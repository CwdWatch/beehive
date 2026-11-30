//! `set_session_context`: replace the model-visible context with an edited message list.
//!
//! The session file stays append-only. The edit appends a compaction entry that hides all
//! earlier history (the mechanism context-repair workflows use), then appends the edited
//! messages as `message` entries after it, and rebuilds the engine context from the branch.

use serde_json::{json, Value};

use bh_types::session::AgentMessage;

use crate::protocol::{response_failure, response_success, DaemonResponse};
use crate::worker::Worker;

const COMMAND: &str = "set_session_context";

/// Fill the bookkeeping fields a hand-written message leaves out, so `{"role": "assistant",
/// "content": "..."}` is enough: `timestamp` (now), and for an assistant message the session's
/// current `api`/`provider`/`model`, zero `usage`, and a `stopReason` that follows its tool calls.
/// A string `content` on an assistant message becomes one text block. Fields that are present stay
/// untouched, so a pasted-back message round-trips exactly.
fn with_defaults(raw: &Value, model: Option<&Value>, now: u64) -> Value {
    let mut message = raw.clone();
    let Some(fields) = message.as_object_mut() else {
        return message;
    };
    fields.entry("timestamp").or_insert(json!(now));
    // There is no mid-conversation system role (Anthropic rejects one), so a `system` message is
    // stored as a custom message of type `system`, which the model receives as a user-role turn.
    if fields.get("role").and_then(Value::as_str) == Some("system") {
        fields.insert("role".into(), json!("custom"));
        fields.entry("customType").or_insert(json!("system"));
        fields.entry("display").or_insert(json!(true));
    }
    match fields.get("role").and_then(Value::as_str) {
        Some("assistant") => {
            if let Some(text) = fields.get("content").and_then(Value::as_str) {
                let block = json!([{ "type": "text", "text": text }]);
                fields.insert("content".into(), block);
            }
            // Without a resolved model the fields stay empty, which providers treat as a message
            // from another model (no provider-specific replay).
            for (field, key) in [("api", "api"), ("provider", "provider"), ("model", "id")] {
                let value = model
                    .and_then(|model| model.get(key))
                    .cloned()
                    .unwrap_or(json!(""));
                fields.entry(field).or_insert(value);
            }
            fields.entry("usage").or_insert_with(|| {
                json!({
                    "input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0,
                    "cost": { "input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0 },
                })
            });
            let calls_tools = fields
                .get("content")
                .and_then(Value::as_array)
                .is_some_and(|blocks| blocks.iter().any(|block| block["type"] == "toolCall"));
            fields.entry("stopReason").or_insert(json!(if calls_tools {
                "toolUse"
            } else {
                "stop"
            }));
        }
        Some("toolResult") => {
            fields.entry("isError").or_insert(json!(false));
        }
        _ => {}
    }
    message
}

impl Worker {
    /// Apply an edited context. Refused while a turn or compaction runs; a list equal to the
    /// current context is a no-op (`changed: false`).
    pub(crate) async fn handle_set_session_context(&self, payload: &Value) -> DaemonResponse {
        if let Err(response) = self.require_created(COMMAND) {
            return response;
        }
        let Some(raw_messages) = payload["messages"].as_array() else {
            return response_failure(
                None,
                COMMAND,
                "messages must be a JSON array of messages",
                None,
            );
        };
        let model = self.engine.model_metadata();
        let now = crate::util::now_ms();
        let mut messages = Vec::new();
        for (index, raw) in raw_messages.iter().enumerate() {
            match serde_json::from_value::<AgentMessage>(with_defaults(raw, model.as_ref(), now)) {
                Ok(message) => messages.push(message),
                Err(error) => {
                    let position = index + 1;
                    return response_failure(
                        None,
                        COMMAND,
                        &format!("Invalid message {position}: {error}"),
                        None,
                    );
                }
            }
        }
        let branch_entries = {
            let mut core = self.core.lock().unwrap();
            if core.busy || core.compacting {
                return response_failure(
                    None,
                    COMMAND,
                    "Cannot edit the context while a turn or compaction is running",
                    None,
                );
            }
            let Some(store) = core.store.as_mut() else {
                return response_failure(None, COMMAND, "Session is still initializing", None);
            };
            let current = bh_core::session::build_session_context(
                &store.branch_file_entries(),
                store.leaf_id(),
            );
            if current.messages == messages {
                return response_success(None, COMMAND, Some(json!({ "changed": false })));
            }
            let (summary, rest) = match messages.split_first() {
                Some((AgentMessage::CompactionSummary(summary), rest)) => (Some(summary), rest),
                _ => (None, messages.as_slice()),
            };
            let mut compaction = json!({
                "summary": summary.map_or("", |summary| summary.summary.as_str()),
                "firstKeptEntryId": "",
                "tokensBefore": summary.map_or(0, |summary| summary.tokens_before),
                "details": { "readFiles": [], "modifiedFiles": [] },
                "fromHook": false,
                "customInstructions": summary.and_then(|summary| summary.custom_instructions.clone()),
                "harnessDigest": summary.and_then(|summary| summary.harness_digest.clone()),
                "harnessStateFingerprint": summary
                    .and_then(|summary| summary.harness_state_fingerprint.clone()),
            });
            compaction
                .as_object_mut()
                .expect("object literal")
                .retain(|_, value| !value.is_null());
            let compaction_time = summary.map_or_else(crate::util::now_iso, |summary| {
                crate::util::iso_from_unix_ms(summary.timestamp)
            });
            let persisted = store
                .persist_entry_at("compaction", compaction, &compaction_time)
                .and_then(|_| {
                    rest.iter().try_for_each(|message| {
                        store
                            .persist_entry("message", json!({ "message": message }))
                            .map(drop)
                    })
                });
            if let Err(error) = persisted {
                return response_failure(None, COMMAND, &format!("{error:#}"), None);
            }
            let branch_entries = store.branch_file_entries();
            core.compacting = true;
            branch_entries
        };
        let rebuilt = crate::branch_navigation::rebuild_engine_context(
            &self.engine,
            branch_entries,
            bh_core::session_engine::goal_driver::GoalBranchReload::SameTimeline,
        )
        .await;
        self.core.lock().unwrap().compacting = false;
        self.idle_notify.notify_waiters();
        match rebuilt {
            Ok(()) => response_success(None, COMMAND, Some(json!({ "changed": true }))),
            Err(error) => response_failure(
                None,
                COMMAND,
                &format!("Context saved, but the live session could not rebuild it: {error}"),
                None,
            ),
        }
    }
}
