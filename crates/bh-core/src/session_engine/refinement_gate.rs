//! The live master switch and model-boundary filtering. Durable history is untouched.

use bh_types::session::AgentMessage;

/// The single live policy read for scheduling, planning, apply, and context delivery.
pub(crate) fn enabled(settings: Option<&crate::settings::SettingsManager>) -> bool {
    settings.is_none_or(|settings| settings.reopen().get_harness_refinements())
}

impl super::AgentSession {
    pub(crate) fn harness_refinements_enabled(&self) -> bool {
        enabled(self.refinement_settings.as_ref())
    }
}

/// Remove only typed harness rows; never interpret a user's quoted text as metadata.
pub(crate) fn without_refinements(messages: Vec<AgentMessage>) -> Vec<AgentMessage> {
    messages
        .into_iter()
        .filter_map(|message| match message {
            AgentMessage::Custom(custom)
                if matches!(
                    custom.custom_type.as_str(),
                    "harness_digest" | "refinement_notice" | "refinement_outcome"
                ) =>
            {
                None
            }
            AgentMessage::CompactionSummary(mut summary) => {
                summary.harness_digest = None;
                summary.harness_state_fingerprint = None;
                Some(AgentMessage::CompactionSummary(summary))
            }
            message @ (AgentMessage::User(_)
            | AgentMessage::Assistant(_)
            | AgentMessage::ToolResult(_)
            | AgentMessage::BashExecution(_)
            | AgentMessage::Custom(_)
            | AgentMessage::BranchSummary(_)) => Some(message),
        })
        .collect()
}

/// Resolve at every provider request, including tool continuations and retries.
/// I/O runs off the async worker. Filtering precedes conversion while provenance is typed.
pub(crate) fn convert_to_llm(
    settings: crate::settings::SettingsManager,
    policy: std::sync::Arc<crate::plugins::PolicySource>,
    reminder_percent: std::sync::Arc<std::sync::atomic::AtomicU8>,
    reminder_window_cap: std::sync::Arc<std::sync::atomic::AtomicU64>,
) -> bh_agent::agent_loop::ConvertToLlmFn {
    let settings = std::sync::Arc::new(settings);
    std::sync::Arc::new(move |messages| {
        let settings = std::sync::Arc::clone(&settings);
        let policy = std::sync::Arc::clone(&policy);
        let reminder_percent = std::sync::Arc::clone(&reminder_percent);
        let reminder_window_cap = std::sync::Arc::clone(&reminder_window_cap);
        Box::pin(async move {
            // Read both policies from the same live settings snapshot.
            let enabled = tokio::task::spawn_blocking(move || {
                let live = settings.reopen();
                let policies = policy.current();
                reminder_percent.store(
                    policies.tool_output_reminder_percent,
                    std::sync::atomic::Ordering::Relaxed,
                );
                reminder_window_cap.store(
                    policies.compaction.threshold_tokens.unwrap_or(0),
                    std::sync::atomic::Ordering::Relaxed,
                );
                live.get_harness_refinements()
            })
            .await?;
            let messages = if enabled {
                messages
            } else {
                messages
                    .into_iter()
                    .filter_map(|message| match message {
                        bh_agent::types::AgentMessage::Custom(custom) => {
                            let typed =
                                serde_json::from_value(serde_json::to_value(custom).ok()?).ok()?;
                            without_refinements(vec![typed])
                                .into_iter()
                                .next()
                                .and_then(|row| super::session_message_to_loop(&row))
                        }
                        message @ bh_agent::types::AgentMessage::Standard(_) => Some(message),
                    })
                    .collect()
            };
            Ok(super::messages::loop_convert_to_llm(messages))
        })
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::settings::SettingsManager;
    use bh_types::ai::{UserContent, UserMessage};

    fn user(text: &str) -> AgentMessage {
        AgentMessage::User(UserMessage {
            content: UserContent::Text(text.to_string()),
            timestamp: 0,
            rest: serde_json::Map::default(),
        })
    }

    #[tokio::test]
    async fn live_request_gate_filters_saved_rows_and_preserves_quoted_user_content() {
        let tmp = tempfile::tempdir().unwrap();
        let mut settings = SettingsManager::create(tmp.path(), tmp.path().join("agent"));
        let convert = convert_to_llm(
            settings.reopen(),
            std::sync::Arc::new(crate::plugins::PolicySource::new(
                tmp.path().to_path_buf(),
                crate::plugins::RouteSession {
                    active_id: String::new(),
                    session_id: String::new(),
                    cwd: String::new(),
                    name: None,
                    depth: 0,
                    is_subagent: false,
                },
                None,
            )),
            std::sync::Arc::default(),
            std::sync::Arc::default(),
        );
        let digest =
            super::super::harness_digest::harness_digest_prompt_row("saved memory", 1, "fp");
        let quote =
            super::super::session_message_to_loop(&user("[harness-digest] quoted user content"))
                .unwrap();
        let messages = vec![digest.clone(), quote.clone()];
        assert_eq!(convert(messages.clone()).await.unwrap().messages.len(), 2);
        settings.set_harness_refinements(false).unwrap();
        let expected = super::super::messages::loop_convert_to_llm(vec![quote]);
        assert_eq!(convert(messages.clone()).await.unwrap(), expected);
        settings.set_harness_refinements(true).unwrap();
        assert_eq!(convert(messages).await.unwrap().messages.len(), 2);
    }

    #[tokio::test]
    async fn cold_and_resumed_disabled_sessions_omit_saved_harness_context() {
        let tmp = tempfile::tempdir().unwrap();
        let agent_dir = tmp.path().join("agent");
        let mut settings = SettingsManager::create(tmp.path(), &agent_dir);
        settings.set_harness_refinements(false).unwrap();
        let model: bh_agent::types::Model = serde_json::from_value(serde_json::json!({
            "id":"m", "name":"m", "api":"test", "provider":"test", "baseUrl":"http://localhost",
            "reasoning":false, "cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0},
            "contextWindow":10000, "maxTokens":100
        }))
        .unwrap();
        for resumed in [false, true] {
            let mut manager = crate::session::manager::SessionManager::in_memory(tmp.path());
            manager.materialize_session_file(Some(tmp.path().join(if resumed {
                "resumed"
            } else {
                "cold"
            })));
            if resumed {
                manager
                    .append_custom_message(
                        "harness_digest",
                        UserContent::Text("saved memory".to_string()),
                        false,
                        None,
                    )
                    .unwrap();
                manager.append_message(user("Continue my work")).unwrap();
            }
            let provider =
                std::sync::Arc::new(bh_agent::scripted::ScriptedProvider::new(model.clone()));
            let engine =
                super::super::engine::create_session(super::super::engine::SessionEngineConfig {
                    cwd: tmp.path().to_path_buf(),
                    agent_dir: agent_dir.clone(),
                    model: Some(model.clone()),
                    stream_fn: Some(provider.stream_fn()),
                    session_manager: Some(manager),
                    daemonless: true,
                    ..Default::default()
                })
                .await
                .unwrap();
            assert!(!engine.session.auto_refine_allowed());
            assert!(engine.session.harness_digest_inputs().await.is_none());
            assert!(engine
                .session
                .pending_digest_prompt_row()
                .await
                .unwrap()
                .is_none());
            let live = engine.session.agent().state().await.messages;
            assert_eq!(
                super::super::messages::loop_convert_to_llm(live)
                    .messages
                    .len(),
                usize::from(resumed)
            );
            // Re-enable without a reload (the busy-session case): the next admission loads state.
            settings.set_harness_refinements(true).unwrap();
            assert!(engine.session.auto_refine_allowed());
            assert!(engine
                .session
                .pending_digest_prompt_row()
                .await
                .unwrap()
                .is_some());
            settings.set_harness_refinements(false).unwrap();
            assert!(engine
                .session
                .pending_digest_prompt_row()
                .await
                .unwrap()
                .is_none());
            settings.set_harness_refinements(true).unwrap();
            assert!(
                engine
                    .session
                    .pending_digest_prompt_row()
                    .await
                    .unwrap()
                    .is_none(),
                "a consumed digest must not be re-armed by disabling and enabling"
            );
            settings.set_harness_refinements(false).unwrap();
            // The history remains inspectable even though it is absent from model context.
            if resumed {
                assert!(engine.session.entries().await.iter().any(|entry| matches!(entry,
                    bh_types::session::FileEntry::CustomMessage { payload, .. } if payload.custom_type == "harness_digest")));
            }
        }
    }

    #[test]
    fn disabled_context_removes_compaction_digest_but_keeps_the_summary() {
        let summary = bh_types::session::CompactionSummaryMessage {
            remote: None,
            summary: "Earlier decisions still apply".to_string(),
            tokens_before: 10,
            retained_message_count: None,
            custom_instructions: None,
            harness_digest: Some("saved memory".to_string()),
            harness_state_fingerprint: Some("fp".to_string()),
            timestamp: 0,
        };
        let mut expected = summary.clone();
        expected.harness_digest = None;
        expected.harness_state_fingerprint = None;
        assert_eq!(
            without_refinements(vec![AgentMessage::CompactionSummary(summary)]),
            vec![AgentMessage::CompactionSummary(expected)]
        );
    }
}
