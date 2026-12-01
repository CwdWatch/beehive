//! Provider-side compaction for one attempt: the model's provider summarizes the cut slice on its
//! server. A readable summary replaces Beehive's summarizer; an opaque one rides the compaction row
//! next to the text summary Beehive still writes. Any failure falls back to Beehive's summarizer.

use bh_types::ai::{Message, Tool};
use bh_types::session::{AgentMessage, CompactionSummaryMessage, RemoteCompaction};

use super::{history_summary_completion_budget, CompactOptions, CompactionAttempt, SummaryBill};
use crate::session_engine::compaction_exec::SummarySlice;

/// The live conversation's system prompt and tools: the provider's summarizer reads them with the
/// messages.
#[derive(Debug, Clone)]
pub struct RemoteCompactionInputs {
    pub system_prompt: String,
    pub tools: Vec<Tool>,
}

/// A provider-side compaction result.
pub(crate) struct RemoteSlice {
    pub(crate) remote: RemoteCompaction,
    /// Present when the provider returned readable summary text.
    pub(crate) summary: Option<SummarySlice>,
}

/// Compact the attempt's cut slice on the provider; `None` when the provider cannot or the call
/// fails.
pub(crate) async fn attempt_remote(
    attempt: &CompactionAttempt,
    options: &CompactOptions<'_>,
    bill: &SummaryBill,
) -> Option<RemoteSlice> {
    let inputs = options.remote.as_ref()?;
    let model = &options.model;
    if !bh_ai::supports_remote_compaction(model) {
        return None;
    }
    let mut session_messages = Vec::new();
    if let Some(previous) = &attempt.previous_compaction {
        session_messages.push(AgentMessage::CompactionSummary(CompactionSummaryMessage {
            summary: previous.summary.clone(),
            tokens_before: previous.tokens_before,
            retained_message_count: None,
            custom_instructions: None,
            harness_digest: None,
            harness_state_fingerprint: None,
            remote: previous.remote.clone(),
            timestamp: 0,
        }));
    }
    session_messages.extend(attempt.history.iter().cloned());
    session_messages.extend(attempt.turn_prefix_messages.iter().cloned());
    let messages: Vec<Message> = crate::session_engine::messages::convert_to_llm(&session_messages)
        .into_iter()
        .filter_map(|message| match message {
            AgentMessage::User(user) => Some(Message::User(user)),
            AgentMessage::Assistant(assistant) => Some(Message::Assistant(assistant)),
            AgentMessage::ToolResult(result) => Some(Message::ToolResult(result)),
            _ => None,
        })
        .collect();
    if messages.is_empty() {
        return None;
    }
    let context = bh_types::ai::Context {
        system_prompt: Some(inputs.system_prompt.clone()),
        messages,
        tools: Some(inputs.tools.clone()),
    };
    let instructions = format!(
        "{}\n\nDo not call tools; respond with the summary text only.",
        // A prior compaction rides in the messages, so the plain prompt (not the update one) applies.
        crate::session_engine::compaction::build_summarization_prompt(
            options.custom_instructions,
            None,
        )
    );
    let cancel = tokio_util::sync::CancellationToken::new();
    let _cancel_on_drop = cancel.clone().drop_guard();
    let stream_options = bh_ai::types::StreamOptions {
        signal: Some(cancel),
        max_tokens: Some(history_summary_completion_budget(
            options.settings.reserve_tokens,
        )),
        session_id: Some(attempt.session_id.clone()),
        api_key: options.api_key.clone(),
        ..Default::default()
    };
    super::super::compaction_trace::trace(
        "compact.remote_request",
        &serde_json::json!({ "provider": model.provider, "model": model.id }),
    );
    let output =
        match bh_ai::compact_remote(model, &context, &stream_options, Some(&instructions)).await {
            Ok(output) => output,
            Err(error) => {
                super::super::compaction_trace::trace(
                    "compact.remote_failed",
                    &serde_json::json!({ "error": error.to_string() }),
                );
                return None;
            }
        };
    bill.add(model, Some(&output.usage));
    super::super::compaction_trace::trace(
        "compact.remote_resolved",
        &serde_json::json!({
            "requestId": output.request_id,
            "readableSummary": output.summary.is_some(),
        }),
    );
    Some(RemoteSlice {
        remote: RemoteCompaction {
            provider: model.provider.clone(),
            model: model.id.clone(),
            payload: output.payload,
        },
        summary: output.summary.map(|summary| SummarySlice {
            summary,
            usage: Some(output.usage),
            truncated: false,
        }),
    })
}
