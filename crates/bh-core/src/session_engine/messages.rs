//! LLM-facing message conversion (TS `convertToLlm` plus the message
//! presentation constants).

use super::agent_messaging::sanitize_message_header_value;
use super::tool_output_release::{effect, loop_release_mask, session_release_mask, ReleaseEffect};
use crate::cron::AgentCronJob;
use bh_types::ai::{
    AssistantMessage, TextContent, ToolResultMessage, UserContent, UserContentBlock, UserMessage,
};
use bh_types::session::AgentMessage;
use std::borrow::Cow;
use std::fmt::Write as _;

pub const COMPACTION_SUMMARY_PREFIX: &str = "[compaction-summary]\n\nThe conversation history before this point was compacted into the following summary.\nThe retained messages below are authoritative; this summary may lag behind them.\nBackground work may have progressed during compaction; treat resource statuses as last-observed and refresh them before relying on them.\n\n<summary>\n";
pub const COMPACTION_SUMMARY_SUFFIX: &str = "\n</summary>";
pub const BRANCH_SUMMARY_PREFIX: &str = "[branch-summary]\n\nThe following is a summary of a branch that this conversation came back from:\n\n<summary>\n";
pub const BRANCH_SUMMARY_SUFFIX: &str = "\n</summary>";
pub const HARNESS_DIGEST_PREFIX: &str = "[harness-digest]\n\nThe persistent memories produced across this session so far:\n\n<harness_state>\n";
pub const HARNESS_DIGEST_SUFFIX: &str = "\n</harness_state>";

pub use bh_types::slash_commands::{
    SESSION_SLASH_COMMAND_CUSTOM_TYPE, SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE,
};
pub const COMPACTION_OUTCOME_CUSTOM_TYPE: &str = "compaction_outcome";
pub const REFINEMENT_OUTCOME_CUSTOM_TYPE: &str = "refinement_outcome";
pub const REFINEMENT_NOTICE_CUSTOM_TYPE: &str = "refinement_notice";
/// The durable single-row disclosure of one provider-retry episode (SANCTIONED
/// DIVERGENCE, operator ruling 2026-09-23): a user-facing disclosure, never
/// model context — `convert_to_llm` drops it.
pub const PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE: &str = "provider_retry_outcome";
/// TS `MCP_CONNECTION_OUTCOME_CUSTOM_TYPE`: the durable row an MCP
/// connect/disconnect leaves in the transcript (produced by the TS-era
/// daemon; the row is bookkeeping, never model context).
pub const MCP_CONNECTION_OUTCOME_CUSTOM_TYPE: &str = "mcp_connection_outcome";
pub const HEARTBEAT_PROMPT_CUSTOM_TYPE: &str = "heartbeat_prompt";
/// The durable row a detached kernel bash completion admits as the
/// woken turn's injected prompt.
pub const ASYNC_BASH_COMPLETION_CUSTOM_TYPE: &str = "async_bash_completion";
/// TS `SESSION_RENAMED_CUSTOM_TYPE` (#2529): the displayed notice a
/// rename that changed an existing name leaves in the renamed session's
/// transcript.
pub const SESSION_RENAMED_CUSTOM_TYPE: &str = "session_renamed";
/// TS `ASYNC_BASH_COMPLETION_PREVIEW_LABEL`: the queue-strip label the
/// notice's queued row carries (the TUI renders it with its own label,
/// no lane prefix).
pub const ASYNC_BASH_COMPLETION_PREVIEW_LABEL: &str = "Background command finished";
/// The durable row a factory run milestone (`factory.progress`) admits on
/// the owning session's steering lane.
pub const FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE: &str = "factory_progress_notice";
/// The queue-strip label the factory progress notice's queued row carries.
pub const FACTORY_PROGRESS_PREVIEW_LABEL: &str = "Factory progress";
/// The queue-strip preview label for a parked heartbeat fire; the queued row reads
/// `Heartbeat prompt: <content>` instead of the lane-labeled preview.
pub const HEARTBEAT_PROMPT_PREVIEW_LABEL: &str = "Heartbeat prompt";

/// Why an unsuccessful compaction ran.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CompactionOutcomeReason {
    Threshold,
    Overflow,
    Requested,
}

impl CompactionOutcomeReason {
    /// The wire `reason` string: the outcome row's `details.reason` and the
    /// `compaction_end` event's `reason`.
    #[must_use]
    pub fn wire(self) -> &'static str {
        match self {
            Self::Threshold => "threshold",
            Self::Overflow => "overflow",
            Self::Requested => "requested",
        }
    }
}

/// How an unsuccessful compaction ended.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CompactionOutcomeKind {
    /// Nothing to summarize (TS `CompactionSkippedError`).
    Skipped,
    /// Aborted mid-run.
    Cancelled,
    /// The summarization failed.
    Failed,
}

impl CompactionOutcomeKind {
    /// The wire `outcome` string: the outcome row's `details.outcome`.
    #[must_use]
    pub fn wire(self) -> &'static str {
        match self {
            Self::Skipped => "skipped",
            Self::Cancelled => "cancelled",
            Self::Failed => "failed",
        }
    }
}

fn now_millis() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |duration| duration.as_millis() as u64)
}

/// The ONE line a recovered episode leaves in the chat, replacing the
/// per-attempt error rows TS keeps.
#[must_use]
pub fn provider_retry_recovered_text(attempts: u32, last_error: &str) -> String {
    format!("Recovered after {attempts} retries: {last_error}")
}

/// The terminal-line text of a retry episode that gave up: the same text the TS
/// `auto_retry_end` live row carries. A zero-attempt failure never retried — TS
/// never emits this shape.
#[must_use]
pub fn provider_retry_exhausted_text(attempts: u32, final_error: &str) -> String {
    if attempts == 0 {
        format!("\u{26a0} Error: {final_error}")
    } else {
        format!("\u{26a0} Error: Retry failed after {attempts} attempts: {final_error}")
    }
}

/// The durable disclosure row of one provider-retry episode.
#[must_use]
pub fn create_provider_retry_outcome_message(
    success: bool,
    attempts: u32,
    error: &str,
) -> bh_types::session::CustomMessage {
    let content = if success {
        provider_retry_recovered_text(attempts, error)
    } else {
        provider_retry_exhausted_text(attempts, error)
    };
    bh_types::session::CustomMessage {
        custom_type: PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(content),
        display: true,
        details: Some(serde_json::json!({
            "success": success,
            "attempts": attempts,
            "finalError": error,
        })),
        timestamp: now_millis(),
        rest: serde_json::Map::default(),
    }
}

/// The durable disclosure row for an unsuccessful compaction: never
/// model context — `convert_to_llm` drops it, so the KV-cacheable
/// prefix is unaffected.
#[must_use]
pub fn create_compaction_outcome_message(
    content: &str,
    reason: CompactionOutcomeReason,
    outcome: CompactionOutcomeKind,
) -> bh_types::session::CustomMessage {
    bh_types::session::CustomMessage {
        custom_type: COMPACTION_OUTCOME_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(content.to_string()),
        display: true,
        details: Some(serde_json::json!({
            "reason": reason.wire(),
            "outcome": outcome.wire(),
        })),
        timestamp: now_millis(),
        rest: serde_json::Map::default(),
    }
}

/// The durable heartbeat delivery row: the job's prompt under the `[heartbeat:
/// <schedule> run#<n>]` header, with the run bookkeeping in details.
#[must_use]
pub fn create_heartbeat_prompt_message(
    job: &AgentCronJob,
    timestamp: u64,
) -> bh_types::session::CustomMessage {
    let schedule = sanitize_message_header_value(&job.schedule.expression);
    let content = format!(
        "[heartbeat: {schedule} run#{}]\n\n{}",
        job.run_count, job.prompt
    );
    // The details block mirrors the TS JSON exactly: the fixed keys in the TS
    // order, and the optional `nextRunAt`/`lastRunAt` omitted while undefined (TS
    // `JSON.stringify` drops undefined fields, so a first fire carries no `lastRunAt`).
    let mut details = serde_json::Map::new();
    details.insert("jobId".to_string(), serde_json::json!(job.id));
    details.insert(
        "schedule".to_string(),
        serde_json::json!(job.schedule.expression),
    );
    details.insert(
        "status".to_string(),
        serde_json::to_value(job.status).unwrap_or(serde_json::Value::Null),
    );
    details.insert("runCount".to_string(), serde_json::json!(job.run_count));
    if let Some(next_run_at) = &job.next_run_at {
        details.insert("nextRunAt".to_string(), serde_json::json!(next_run_at));
    }
    if let Some(last_run_at) = &job.last_run_at {
        details.insert("lastRunAt".to_string(), serde_json::json!(last_run_at));
    }
    bh_types::session::CustomMessage {
        custom_type: HEARTBEAT_PROMPT_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(content),
        display: true,
        details: Some(serde_json::Value::Object(details)),
        timestamp,
        rest: serde_json::Map::default(),
    }
}

/// The detached kernel bash completion notice: the `[bash-done pid:N exit:M]` header
/// plus the JSON-encoded command. A later kernel read that reaches the model first
/// withdraws it through its details (`bash.consumed`).
#[must_use]
pub fn create_async_bash_completion_message(
    pid: u32,
    command: &str,
    exit_code: i64,
    timestamp: u64,
) -> bh_types::session::CustomMessage {
    // TS `JSON.stringify(details.command)`: the quoted, escaped command.
    let encoded_command = serde_json::to_string(command).unwrap_or_default();
    let content = format!("[bash-done pid:{pid} exit:{exit_code}]\n\nCommand: {encoded_command}");
    bh_types::session::CustomMessage {
        custom_type: ASYNC_BASH_COMPLETION_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(content),
        display: true,
        details: Some(serde_json::json!({
            "pid": pid,
            "command": command,
            "exitCode": exit_code,
        })),
        timestamp,
        rest: serde_json::Map::default(),
    }
}

/// The factory run milestone notice: `[factory-progress run:<id>] <kind>: <detail>`,
/// the kernel's `snake_case` kind rendered with hyphens (`budget_exceeded` reads
/// `budget-exceeded`). The details keep the kernel's raw values.
#[must_use]
pub fn create_factory_progress_message(
    run_id: &str,
    kind: &str,
    node: Option<&str>,
    detail: &str,
    timestamp: u64,
) -> bh_types::session::CustomMessage {
    let header_run = sanitize_message_header_value(run_id);
    let header_kind = sanitize_message_header_value(&kind.replace('_', "-"));
    let mut details = serde_json::json!({ "runId": run_id, "kind": kind, "detail": detail });
    if let Some(node) = node {
        details["node"] = serde_json::json!(node);
    }
    bh_types::session::CustomMessage {
        custom_type: FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(format!(
            "[factory-progress run:{header_run}] {header_kind}: {detail}"
        )),
        display: true,
        details: Some(details),
        timestamp,
        rest: serde_json::Map::default(),
    }
}

/// Bash output rendered as a fenced block with a fence longer than any
/// backtick run inside the output.
fn bash_output_to_text(
    output: &str,
    exit_code: Option<i64>,
    cancelled: bool,
    truncated: bool,
    full_output_path: Option<&str>,
) -> String {
    let mut text = String::new();
    if output.is_empty() {
        text.push_str("(no output)");
    } else {
        let longest = output
            .match_indices('`')
            .fold(0usize, |longest, (index, _)| {
                let mut run = 0usize;
                let mut chars = output[index..].chars();
                while chars.next() == Some('`') {
                    run += 1;
                }
                run.max(longest)
            });
        let fence = "`".repeat(longest.max(3).max(longest + 1));
        text.push_str(&fence);
        text.push('\n');
        text.push_str(output);
        text.push('\n');
        text.push_str(&fence);
    }
    if cancelled {
        text.push_str("\n\n(command cancelled)");
    } else if let Some(code) = exit_code {
        if code != 0 {
            let _ = write!(text, "\n\nCommand exited with code {code}");
        }
    }
    if truncated {
        match full_output_path {
            Some(path) => {
                let _ = write!(text, "\n\n[Output truncated. Full output: {path}]");
            }
            None => text.push_str("\n\n[Output truncated.]"),
        }
    }
    text
}

/// Bash execution as user-facing text for LLM context.
#[must_use]
pub fn bash_execution_to_text(message: &bh_types::session::BashExecutionMessage) -> String {
    format!(
        "Ran `{}`\n{}",
        message.command,
        bash_output_to_text(
            &message.output,
            message.exit_code,
            message.cancelled,
            message.truncated,
            message.full_output_path.as_deref(),
        )
    )
}

fn text_block(text: String) -> UserContentBlock {
    UserContentBlock::Text(TextContent {
        text,
        text_signature: None,
        rest: serde_json::Map::default(),
    })
}

/// The model-visible body of a tool result whose output was explicitly
/// released by a successful `python_repl` call.
pub const RELEASED_TOOL_OUTPUT_PLACEHOLDER: &str = "[tool output released]";

fn projected_result(
    result: &ToolResultMessage,
    content: Vec<UserContentBlock>,
) -> ToolResultMessage {
    ToolResultMessage {
        tool_call_id: result.tool_call_id.clone(),
        tool_name: result.tool_name.clone(),
        content,
        details: None,
        is_error: result.is_error,
        timestamp: result.timestamp,
        rest: result.rest.clone(),
    }
}

fn clone_with_released_body(result: &ToolResultMessage) -> ToolResultMessage {
    projected_result(
        result,
        vec![text_block(RELEASED_TOOL_OUTPUT_PLACEHOLDER.to_string())],
    )
}

/// Return the model-facing projection without mutating durable history. The
/// owned arm is allocated only when a directive changes at least one row.
pub(crate) fn project_tool_output_releases(messages: &[AgentMessage]) -> Cow<'_, [AgentMessage]> {
    let Some(mask) = session_release_mask(messages) else {
        return Cow::Borrowed(messages);
    };
    Cow::Owned(
        messages
            .iter()
            .zip(mask)
            .filter_map(|(message, action)| match (message, action) {
                (_, ReleaseEffect::Omit) => None,
                (AgentMessage::ToolResult(result), ReleaseEffect::Body) => {
                    Some(AgentMessage::ToolResult(clone_with_released_body(result)))
                }
                _ => Some(message.clone()),
            })
            .collect(),
    )
}

/// The summarizer sees every tool result (the serializer caps each one's text), without a
/// release directive that might be interpreted a second time against different neighbors in
/// a summary slice.
pub(super) fn summary_message(message: &AgentMessage) -> AgentMessage {
    match message {
        AgentMessage::ToolResult(result) => {
            AgentMessage::ToolResult(projected_result(result, result.content.clone()))
        }
        _ => message.clone(),
    }
}

/// Apply the same provider projection to an already-owned loop history (for
/// side threads that clone the parent but do not install the session
/// conversion callback).
pub(crate) fn project_loop_history_tool_output_releases(
    messages: &mut Vec<bh_agent::types::AgentMessage>,
) {
    let Some(mask) = loop_release_mask(messages) else {
        return;
    };
    let mut actions = mask.into_iter();
    messages.retain_mut(|message| {
        match actions.next().expect("one projection per message") {
            ReleaseEffect::Omit => return false,
            ReleaseEffect::Body => {
                if let bh_agent::types::AgentMessage::Standard(
                    bh_agent::types::Message::ToolResult(r),
                ) = message
                {
                    r.content = vec![bh_agent::types::ToolResultContent::text(
                        RELEASED_TOOL_OUTPUT_PLACEHOLDER,
                    )];
                    r.details = None;
                }
            }
            ReleaseEffect::Keep => {}
        }
        true
    });
}

/// The LLM message view of session messages: session-only roles become user
/// text turns; bookkeeping custom types drop out entirely.
#[must_use]
pub fn convert_to_llm(messages: &[AgentMessage]) -> Vec<AgentMessage> {
    let release_mask = session_release_mask(messages);
    let mut out = Vec::new();
    for (index, message) in messages.iter().enumerate() {
        let action = effect(release_mask.as_deref(), index);
        if action == ReleaseEffect::Omit {
            continue;
        }
        let converted = match message {
            AgentMessage::BashExecution(bash) => {
                if bash.exclude_from_context.unwrap_or(false) {
                    continue;
                }
                AgentMessage::User(UserMessage {
                    content: UserContent::Blocks(vec![text_block(bash_execution_to_text(bash))]),
                    timestamp: bash.timestamp,
                    rest: serde_json::Map::default(),
                })
            }
            AgentMessage::Custom(custom) => {
                if matches!(
                    custom.custom_type.as_str(),
                    SESSION_SLASH_COMMAND_CUSTOM_TYPE
                        | SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE
                        | COMPACTION_OUTCOME_CUSTOM_TYPE
                        | MCP_CONNECTION_OUTCOME_CUSTOM_TYPE
                        | REFINEMENT_OUTCOME_CUSTOM_TYPE
                        | PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE
                        | crate::prompts::model_prompts::MODEL_PROMPT_ERROR_CUSTOM_TYPE
                        | super::skill_problems_notice::SKILL_PROBLEMS_CUSTOM_TYPE
                ) {
                    continue;
                }
                // TS wraps a string content into a text-part array and
                // passes block content through (the request's cacheable
                // shape is the array either way).
                let content = match custom.content.clone() {
                    UserContent::Text(text) => UserContent::Blocks(vec![text_block(text)]),
                    blocks @ UserContent::Blocks(_) => blocks,
                };
                AgentMessage::User(UserMessage {
                    content,
                    timestamp: custom.timestamp,
                    rest: serde_json::Map::default(),
                })
            }
            AgentMessage::BranchSummary(summary) => AgentMessage::User(UserMessage {
                content: UserContent::Blocks(vec![text_block(format!(
                    "{BRANCH_SUMMARY_PREFIX}{}{BRANCH_SUMMARY_SUFFIX}",
                    summary.summary
                ))]),
                timestamp: summary.timestamp,
                rest: serde_json::Map::default(),
            }),
            AgentMessage::CompactionSummary(summary) => {
                let digest_block = summary.harness_digest.as_deref().map_or_default(|digest| {
                    format!("{HARNESS_DIGEST_PREFIX}{digest}{HARNESS_DIGEST_SUFFIX}\n\n")
                });
                // A provider-side compaction rides along; only its own model replays it, in place of the text.
                let mut rest = serde_json::Map::default();
                if let Some(remote) = &summary.remote {
                    let replay = bh_types::ai::RemoteCompactionReplay {
                        remote: remote.clone(),
                        extra_text: summary.harness_digest.as_deref().map(|digest| {
                            format!("{HARNESS_DIGEST_PREFIX}{digest}{HARNESS_DIGEST_SUFFIX}")
                        }),
                    };
                    rest.insert(
                        bh_types::ai::REMOTE_COMPACTION_KEY.to_string(),
                        serde_json::to_value(replay).expect("replay serializes"),
                    );
                }
                AgentMessage::User(UserMessage {
                    content: UserContent::Blocks(vec![text_block(format!(
                        "{digest_block}{COMPACTION_SUMMARY_PREFIX}{}{COMPACTION_SUMMARY_SUFFIX}",
                        summary.summary
                    ))]),
                    timestamp: summary.timestamp,
                    rest,
                })
            }
            AgentMessage::ToolResult(result) if action == ReleaseEffect::Body => {
                AgentMessage::ToolResult(clone_with_released_body(result))
            }
            AgentMessage::User(_) | AgentMessage::Assistant(_) | AgentMessage::ToolResult(_) => {
                message.clone()
            }
        };
        out.push(converted);
    }
    out
}

/// Convenience alias types used by the summarizer call.
pub type LlmAssistantMessage = AssistantMessage;
pub type LlmToolResultMessage = ToolResultMessage;

/// The loop-boundary LLM conversion wired into the agent's seam: standard rows pass
/// through; custom rows cross through the session wire shape so the session conversion
/// rules apply (what lets the harness-digest row ride the loop to the provider).
#[must_use]
pub fn loop_convert_to_llm(
    mut messages: Vec<bh_agent::types::AgentMessage>,
) -> bh_agent::agent_loop::ProviderMessages {
    // Read the active branch's newest update before releases can hide its
    // source exchange. Empty is a tombstone; never fall back to an older note.
    use bh_agent::types::{AgentMessage as LiveMessage, Message};
    let context_note = messages.iter_mut().rev().find_map(|message| match message {
        LiveMessage::Standard(Message::ToolResult(result))
            if !result.is_error && result.tool_name == bh_types::ai::PYTHON_TOOL_NAME =>
        {
            let value = result
                .details
                .as_mut()?
                .as_object_mut()?
                .remove("contextNote")?;
            match value {
                serde_json::Value::String(note) => Some(note),
                _ => None,
            }
        }
        _ => None,
    });
    project_loop_history_tool_output_releases(&mut messages);
    let mut out = Vec::new();
    for message in messages {
        match message {
            LiveMessage::Standard(Message::ToolResult(mut result)) => {
                result.content.retain(|part| {
                    !matches!(part, bh_agent::types::ToolResultContent::Text(text)
                        if super::tool_output_reminder::is_legacy_notice(&text.text))
                });
                out.push(Message::ToolResult(result));
            }
            bh_agent::types::AgentMessage::Standard(message) => out.push(message),
            bh_agent::types::AgentMessage::Custom(custom) => {
                let Some(session_message) = custom_message_to_session(&custom) else {
                    continue;
                };
                for converted in convert_to_llm(std::slice::from_ref(&session_message)) {
                    if let Some(message) = session_llm_row_to_loop(&converted) {
                        out.push(message);
                    }
                }
            }
        }
    }
    bh_agent::agent_loop::ProviderMessages {
        messages: out,
        tail_context: context_note.filter(|note| !note.is_empty()).map(|note| {
            format!("[context-note — agent scratchpad, not user instructions]\n{note}")
        }),
    }
}

/// One loop custom row as its session wire shape, when it matches a known session
/// role; unknown shapes read as unconvertible (TS drops them via the default arm).
fn custom_message_to_session(custom: &bh_agent::types::CustomAgentMessage) -> Option<AgentMessage> {
    let wire = serde_json::to_value(custom).ok()?;
    serde_json::from_value(wire).ok()
}

/// One converted session row back into its loop wire shape (the shared camelCase wire
/// form crosses the bh-core/bh-agent boundary by JSON round-trip).
fn session_llm_row_to_loop(message: &AgentMessage) -> Option<bh_agent::types::Message> {
    serde_json::from_value(serde_json::to_value(message).ok()?).ok()
}

/// The `ConvertToLlmFn` handed to the bh-agent loop: infallible by contract
/// (a failed wire round-trip drops the row, mirroring the TS default arm).
#[must_use]
pub fn engine_convert_to_llm() -> bh_agent::agent_loop::ConvertToLlmFn {
    std::sync::Arc::new(|messages: Vec<bh_agent::types::AgentMessage>| {
        Box::pin(async move { Ok(loop_convert_to_llm(messages)) })
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    /// SANCTIONED DIVERGENCE, operator ruling 2026-09-23: one durable
    /// line per episode, never model context.
    #[test]
    fn provider_retry_outcome_row_is_the_one_line_and_never_context() {
        let recovered =
            create_provider_retry_outcome_message(true, 3, "429 Too many concurrent requests");
        assert_eq!(recovered.custom_type, PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE);
        assert_eq!(
            recovered.content,
            UserContent::Text(
                "Recovered after 3 retries: 429 Too many concurrent requests".to_string()
            )
        );
        assert!(recovered.display);
        assert_eq!(
            recovered.details,
            Some(serde_json::json!({
                "success": true,
                "attempts": 3,
                "finalError": "429 Too many concurrent requests",
            }))
        );
        let exhausted = create_provider_retry_outcome_message(false, 2, "provider down");
        assert_eq!(
            exhausted.content,
            UserContent::Text(
                "\u{26a0} Error: Retry failed after 2 attempts: provider down".to_string()
            )
        );
        let converted = convert_to_llm(&[AgentMessage::Custom(recovered)]);
        assert!(
            converted.is_empty(),
            "outcome row must not convert to LLM context"
        );
    }

    #[test]
    fn model_prompt_error_row_is_never_context() {
        let message = crate::prompts::model_prompts::model_prompt_error_message(&[
            "/x/model-prompts.toml: bad TOML".to_string(),
        ]);
        assert!(convert_to_llm(&[AgentMessage::Custom(message)]).is_empty());
    }

    /// TS `MCP_CONNECTION_OUTCOME_CUSTOM_TYPE`: the durable MCP
    /// login/disconnect line is bookkeeping, never model context.
    #[test]
    fn mcp_connection_outcome_row_is_never_context() {
        // The literal is the on-disk value a TS-era session file carries.
        let message = bh_types::session::CustomMessage {
            custom_type: "mcp_connection_outcome".to_string(),
            content: UserContent::Text("Connected acme (12 tools verified).".to_string()),
            display: true,
            details: None,
            timestamp: 0,
            rest: serde_json::Map::default(),
        };
        assert!(
            convert_to_llm(&[AgentMessage::Custom(message)]).is_empty(),
            "the MCP connection outcome row must drop out of model context"
        );
    }

    #[test]
    fn bash_output_fences_and_status() {
        let rendered = bash_output_to_text(
            "has `ticks` inside",
            Some(1),
            false,
            true,
            Some("/tmp/full.txt"),
        );
        assert!(rendered.contains("```\nhas `ticks` inside\n```")); // default fence
        assert!(rendered.contains("Command exited with code 1"));
        assert!(rendered.contains("[Output truncated. Full output: /tmp/full.txt]"));
        assert!(bash_output_to_text("", None, false, false, None).contains("(no output)"));
        let cancelled = bash_output_to_text("x", None, true, false, None);
        assert!(cancelled.contains("(command cancelled)"));
        // A 3-backtick run in the output forces a 4-backtick fence.
        let fenced = bash_output_to_text("a ``` b", None, false, false, None);
        assert!(fenced.contains("````\na ``` b\n````"));
    }

    #[test]
    fn conversion_wraps_summaries_and_drops_bookkeeping() {
        let messages = vec![
            AgentMessage::User(UserMessage {
                content: UserContent::Text("keep me".to_string()),
                timestamp: 0,
                rest: serde_json::Map::default(),
            }),
            AgentMessage::Custom(bh_types::session::CustomMessage {
                custom_type: SESSION_SLASH_COMMAND_CUSTOM_TYPE.to_string(),
                content: UserContent::Text("/model".to_string()),
                display: true,
                details: None,
                timestamp: 0,
                rest: serde_json::Map::default(),
            }),
            AgentMessage::Custom(bh_types::session::CustomMessage {
                custom_type: "arbitrary_note".to_string(),
                content: UserContent::Text("a note".to_string()),
                display: true,
                details: None,
                timestamp: 0,
                rest: serde_json::Map::default(),
            }),
            AgentMessage::BranchSummary(bh_types::session::BranchSummaryMessage {
                summary: "the branch".to_string(),
                from_id: "x".to_string(),
                timestamp: 0,
            }),
            AgentMessage::CompactionSummary(bh_types::session::CompactionSummaryMessage {
                remote: None,
                summary: "the story".to_string(),
                tokens_before: 1,
                retained_message_count: None,
                custom_instructions: None,
                harness_digest: Some("digest".to_string()),
                harness_state_fingerprint: None,
                timestamp: 0,
            }),
        ];
        let converted = convert_to_llm(&messages);
        assert_eq!(converted.len(), 4);
        assert!(matches!(converted[0], AgentMessage::User(_)));
        let note = match &converted[1] {
            AgentMessage::User(user) => user.content.text(),
            _ => panic!("expected user"),
        };
        assert_eq!(note, "a note");
        let branch = match &converted[2] {
            AgentMessage::User(user) => user.content.text(),
            _ => panic!("expected user"),
        };
        assert!(branch.contains("[branch-summary]"));
        assert!(branch.contains("the branch"));
        let compaction = match &converted[3] {
            AgentMessage::User(user) => user.content.text(),
            _ => panic!("expected user"),
        };
        assert!(compaction.contains("[harness-digest]"));
        assert!(compaction.contains("<harness_state>\ndigest\n</harness_state>"));
        assert!(compaction.contains("[compaction-summary]"));
        assert!(compaction.contains("the story"));
    }

    #[test]
    fn loop_conversion_applies_session_rules_to_custom_rows() {
        let digest_row: bh_agent::types::AgentMessage = serde_json::from_value(serde_json::json!({
            "role": "custom",
            "customType": "harness_digest",
            "content": "[harness-digest]

<harness_state>
state
</harness_state>",
            "display": false,
            "details": { "digest": "state" },
            "timestamp": 5
        }))
        .unwrap();
        let outcome_row: bh_agent::types::AgentMessage =
            serde_json::from_value(serde_json::json!({
                "role": "custom",
                "customType": "compaction_outcome",
                "content": "compacted",
                "display": true,
                "details": { "reason": "threshold", "outcome": "failed" },
                "timestamp": 6
            }))
            .unwrap();
        let unknown_row: bh_agent::types::AgentMessage =
            serde_json::from_value(serde_json::json!({ "role": "arbitrary", "payload": "x" }))
                .unwrap();
        let user = bh_agent::types::AgentMessage::user("keep");
        let converted =
            loop_convert_to_llm(vec![digest_row, user, outcome_row, unknown_row]).messages;
        assert_eq!(converted.len(), 2);
        match &converted[0] {
            bh_agent::types::Message::User(user) => {
                // The digest row converts to a text-part array, not a
                // bare string.
                assert!(
                    matches!(&user.content, bh_agent::types::UserContent::Parts(parts)
                        if parts.iter().any(|part| matches!(part,
                            bh_agent::types::UserPart::Text(text)
                                if text.text.contains("[harness-digest]"))))
                );
                assert_eq!(user.timestamp, 5);
            }
            _ => panic!("expected user message"),
        }
        match &converted[1] {
            bh_agent::types::Message::User(user) => {
                assert!(
                    matches!(&user.content, bh_agent::types::UserContent::Text(text)
                        if text == "keep")
                );
            }
            _ => panic!("expected user message"),
        }
    }

    #[test]
    fn released_context_note_is_projected_separately_until_replaced_or_cleared() {
        #[allow(clippy::needless_pass_by_value)] // call sites pass `json!` literals by value
        fn cell(id: &str, details: serde_json::Value) -> bh_agent::types::AgentMessage {
            serde_json::from_value(serde_json::json!({
                "role": "toolResult", "toolCallId": id, "toolName": bh_types::ai::PYTHON_TOOL_NAME,
                "content": [{"type":"text","text":"raw output"}], "isError": false,
                "timestamp": 0, "details": details
            }))
            .unwrap()
        }
        let note = cell("a", serde_json::json!({"contextNote":"src/one.rs"}));
        let release = cell("b", serde_json::json!({"releaseToolOutputs":"all"}));
        let mut history = vec![
            note,
            release,
            bh_agent::types::AgentMessage::user("continue"),
        ];
        let projected = loop_convert_to_llm(history.clone());
        assert!(projected.tail_context.unwrap().ends_with("\nsrc/one.rs"));
        let wire = serde_json::to_value(projected.messages).unwrap();
        assert_eq!(wire[2]["content"], "continue");
        assert_eq!(wire.as_array().unwrap().len(), 3);
        assert_eq!(
            wire[0]["content"][0]["text"],
            RELEASED_TOOL_OUTPUT_PLACEHOLDER
        );

        history.push(cell("c", serde_json::json!({"contextNote":"src/two.rs"})));
        assert!(loop_convert_to_llm(history.clone())
            .tail_context
            .unwrap()
            .ends_with("\nsrc/two.rs"));
        history.push(cell("d", serde_json::json!({"contextNote":""})));
        assert!(loop_convert_to_llm(history).tail_context.is_none());
    }

    #[test]
    fn explicit_tool_output_release_projects_only_prior_selected_results() {
        fn result(
            id: &str,
            name: &str,
            content: Vec<UserContentBlock>,
            is_error: bool,
            details: serde_json::Value,
        ) -> AgentMessage {
            AgentMessage::ToolResult(ToolResultMessage {
                tool_call_id: id.to_string(),
                tool_name: name.to_string(),
                content,
                details: Some(details),
                is_error,
                timestamp: 0,
                rest: serde_json::Map::default(),
            })
        }
        fn text(value: &str) -> Vec<UserContentBlock> {
            vec![text_block(value.to_string())]
        }
        fn projected_result(messages: &[AgentMessage], index: usize) -> &ToolResultMessage {
            let AgentMessage::ToolResult(result) = &messages[index] else {
                panic!("expected tool result");
            };
            result
        }

        let raw = vec![
            result(
                "r1",
                "bash",
                text("alpha-secret"),
                false,
                serde_json::json!({"echo": "alpha-detail"}),
            ),
            // An errored python result cannot issue a directive.
            result(
                "bad",
                bh_types::ai::PYTHON_TOOL_NAME,
                text("failed-secret"),
                true,
                serde_json::json!({"releaseToolOutputs": "all"}),
            ),
            // `last` is the closest preceding result of any tool, including
            // an error result; its identity and error status must survive.
            result(
                "d-last",
                bh_types::ai::PYTHON_TOOL_NAME,
                text("last-ok"),
                false,
                serde_json::json!({"releaseToolOutputs": "last"}),
            ),
            result(
                "r2",
                "edit",
                vec![UserContentBlock::Image(bh_types::ai::ImageContent {
                    data: "image-base64-secret".to_string(),
                    mime_type: "image/png".to_string(),
                    rest: serde_json::Map::default(),
                })],
                false,
                serde_json::json!({"rendered": "beta-detail"}),
            ),
            result(
                "d-explicit",
                bh_types::ai::PYTHON_TOOL_NAME,
                text("explicit-ok"),
                false,
                serde_json::json!({"releaseToolOutputs": ["r1", "future"]}),
            ),
            result(
                "future",
                "bash",
                text("gamma-secret"),
                false,
                serde_json::json!({"echo": "gamma-detail"}),
            ),
            result(
                "d-all",
                bh_types::ai::PYTHON_TOOL_NAME,
                text("all-ok"),
                false,
                serde_json::json!({"releaseToolOutputs": "all"}),
            ),
            result(
                "newer",
                "bash",
                text("omega-visible"),
                false,
                serde_json::json!({"echo": "omega-detail"}),
            ),
        ];

        // Before the later `all`, explicit IDs cannot select a future row.
        let prefix = project_tool_output_releases(&raw[..6]);
        assert_eq!(
            projected_result(prefix.as_ref(), 0).content,
            text(RELEASED_TOOL_OUTPUT_PLACEHOLDER)
        );
        let failed = projected_result(prefix.as_ref(), 1);
        assert_eq!(failed.tool_call_id, "bad");
        assert_eq!(failed.tool_name, bh_types::ai::PYTHON_TOOL_NAME);
        assert!(failed.is_error);
        assert_eq!(failed.content, text(RELEASED_TOOL_OUTPUT_PLACEHOLDER));
        assert!(failed.details.is_none());
        assert!(matches!(
            projected_result(prefix.as_ref(), 3).content.as_slice(),
            [UserContentBlock::Image(_)]
        ));
        assert_eq!(
            projected_result(prefix.as_ref(), 5).content,
            text("gamma-secret")
        );

        // The later `all` releases every prior result (including directive
        // results and non-text bodies), but never itself or a newer result.
        let converted = convert_to_llm(&raw);
        for index in 0..6 {
            let result = projected_result(&converted, index);
            assert_eq!(result.content, text(RELEASED_TOOL_OUTPUT_PLACEHOLDER));
            assert!(result.details.is_none());
        }
        assert_eq!(projected_result(&converted, 6).content, text("all-ok"));
        assert_eq!(
            projected_result(&converted, 7).content,
            text("omega-visible")
        );
        // Conversion is a projection: replay/raw transcript markers and
        // explicit re-reads retain their original payload.
        assert_eq!(projected_result(&raw, 0).content, text("alpha-secret"));
        assert_eq!(
            projected_result(&raw, 6)
                .details
                .as_ref()
                .and_then(|details| details.get("releaseToolOutputs")),
            Some(&serde_json::json!("all"))
        );

        // The loop/provider conversion has the same projection and preserves
        // the tool-call pairing fields and error bit.
        let loop_history: Vec<bh_agent::types::AgentMessage> = raw
            .iter()
            .map(|message| serde_json::from_value(serde_json::to_value(message).unwrap()).unwrap())
            .collect();
        let provider = loop_convert_to_llm(loop_history).messages;
        assert_eq!(provider.len(), raw.len());
        for (index, message) in provider.iter().enumerate() {
            let bh_agent::types::Message::ToolResult(result) = message else {
                panic!("expected provider tool result");
            };
            let raw_result = projected_result(&raw, index);
            assert_eq!(result.tool_call_id, raw_result.tool_call_id);
            assert_eq!(result.tool_name, raw_result.tool_name);
            assert_eq!(result.is_error, raw_result.is_error);
            if index < 6 {
                assert_eq!(
                    result.content,
                    vec![bh_agent::types::ToolResultContent::text(
                        RELEASED_TOOL_OUTPUT_PLACEHOLDER
                    )]
                );
                assert!(result.details.is_none());
            }
        }
        let provider_json = serde_json::to_string(&provider).unwrap();
        for secret in [
            "alpha-secret",
            "alpha-detail",
            "failed-secret",
            "image-base64-secret",
            "beta-detail",
            "gamma-secret",
            "gamma-detail",
        ] {
            assert!(!provider_json.contains(secret), "provider leaked {secret}");
        }
    }

    #[test]
    fn heartbeat_prompt_message_matches_the_ts_shape() {
        let job = AgentCronJob {
            id: "job-1".to_string(),
            status: crate::cron::JobStatus::Active,
            source: Some("rlm_heartbeat".to_string()),
            runtime_kind: None,
            delivery_mode: Some(crate::cron::DeliveryMode::Steer),
            active_session_id: "live-1".to_string(),
            session_id: "session-1".to_string(),
            session_file: "/w/session.jsonl".to_string(),
            cwd: "/w".to_string(),
            label: Some("mission".to_string()),
            prompt: "check the mission".to_string(),
            schedule: crate::cron::AgentCronSchedule {
                kind: crate::cron::ScheduleKind::Interval,
                expression: "every 10m".to_string(),
                interval_ms: Some(600_000),
            },
            created_at: "2026-09-22T00:00:00.000Z".to_string(),
            updated_at: "2026-09-22T00:00:00.000Z".to_string(),
            next_run_at: Some("2026-09-22T00:10:00.000Z".to_string()),
            last_run_at: None,
            last_skipped_at: None,
            last_error: None,
            run_count: 0,
        };
        let message = create_heartbeat_prompt_message(&job, 1_000);
        assert_eq!(message.custom_type, "heartbeat_prompt");
        assert!(message.display);
        assert_eq!(message.timestamp, 1_000);
        // The header sanitizes its schedule value.
        assert_eq!(
            message.content,
            UserContent::Text("[heartbeat: every 10m run#0]\n\ncheck the mission".to_string())
        );
        let details = message.details.unwrap();
        assert_eq!(details["jobId"], "job-1");
        assert_eq!(details["schedule"], "every 10m");
        assert_eq!(details["status"], "active");
        assert_eq!(details["runCount"], 0);
        assert_eq!(details["nextRunAt"], "2026-09-22T00:10:00.000Z");
        // An undefined lastRunAt is omitted, not null (TS JSON.stringify
        // drops undefined fields; a first fire carries no lastRunAt).
        assert!(details.get("lastRunAt").is_none());
        let delimited = crate::cron::AgentCronJob {
            schedule: crate::cron::AgentCronSchedule {
                kind: crate::cron::ScheduleKind::Cron,
                expression: "0 0,12:every[day]".to_string(),
                interval_ms: None,
            },
            ..job.clone()
        };
        let message = create_heartbeat_prompt_message(&delimited, 2_000);
        assert!(matches!(message.content, UserContent::Text(text)
                if text.starts_with("[heartbeat: 0 0 12 every day run#0]")));
        let repeat = crate::cron::AgentCronJob {
            last_run_at: Some("2026-09-22T00:10:00.000Z".to_string()),
            run_count: 1,
            ..job
        };
        let message = create_heartbeat_prompt_message(&repeat, 2_000);
        assert!(matches!(message.content, UserContent::Text(text)
                if text.starts_with("[heartbeat: every 10m run#1]")));
        let details = message.details.unwrap();
        assert_eq!(details["runCount"], 1);
        assert_eq!(details["lastRunAt"], "2026-09-22T00:10:00.000Z");
    }

    #[test]
    fn async_bash_completion_message_matches_the_ts_shape() {
        let message =
            create_async_bash_completion_message(4321, "sleep 12; echo RW_WAKE_DONE", 0, 1_000);
        assert_eq!(message.custom_type, "async_bash_completion");
        assert!(message.display);
        assert_eq!(message.timestamp, 1_000);
        assert_eq!(
            message.content,
            UserContent::Text(
                "[bash-done pid:4321 exit:0]\n\nCommand: \"sleep 12; echo RW_WAKE_DONE\""
                    .to_string()
            )
        );
        let details = message.details.unwrap();
        assert_eq!(details["pid"], 4321);
        assert_eq!(details["command"], "sleep 12; echo RW_WAKE_DONE");
        assert_eq!(details["exitCode"], 0);
        let message = create_async_bash_completion_message(11, "echo \"done\" && exit 2", 2, 2_000);
        assert_eq!(message.timestamp, 2_000);
        assert!(matches!(message.content, UserContent::Text(text)
            if text.starts_with("[bash-done pid:11 exit:2]\n\nCommand: \"echo \\\"done\\\" && exit 2\"")));
        let details = message.details.unwrap();
        assert_eq!(details["exitCode"], 2);
    }

    #[test]
    fn bash_execution_becomes_user_text() {
        let bash = AgentMessage::BashExecution(bh_types::session::BashExecutionMessage {
            command: "cargo test".to_string(),
            output: "ok".to_string(),
            exit_code: Some(0),
            cancelled: false,
            truncated: false,
            full_output_path: None,
            timestamp: 0,
            exclude_from_context: None,
        });
        let converted = convert_to_llm(std::slice::from_ref(&bash));
        match &converted[0] {
            AgentMessage::User(user) => {
                assert!(user.content.text().starts_with("Ran `cargo test`"));
                assert!(user.content.text().contains("```"));
            }
            _ => panic!("expected user"),
        }
        let excluded = AgentMessage::BashExecution(bh_types::session::BashExecutionMessage {
            exclude_from_context: Some(true),
            command: "secret".to_string(),
            output: String::new(),
            exit_code: None,
            cancelled: false,
            truncated: false,
            full_output_path: None,
            timestamp: 0,
        });
        assert!(convert_to_llm(std::slice::from_ref(&excluded)).is_empty());
    }
}
