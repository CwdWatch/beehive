use super::*;
use crate::refinement::executor::RefinerFn;
use bh_agent::agent::{Agent, AgentOptions};
use bh_types::ai::{AssistantContentBlock, AssistantMessage, Model, StopReason, TextContent};
use std::sync::Arc;
use tempfile::TempDir;

fn text_assistant(text: &str) -> AssistantMessage {
    AssistantMessage {
        content: vec![AssistantContentBlock::Text(TextContent {
            text: text.to_string(),
            text_signature: None,
            rest: serde_json::Map::default(),
        })],
        api: "openai-completions".to_string(),
        provider: "test".to_string(),
        model: "m".to_string(),
        response_model: None,
        response_id: None,
        diagnostics: None,
        usage: bh_types::ai::Usage::default(),
        stop_reason: StopReason::Stop,
        stop_reason_raw: None,
        error_message: None,
        timestamp: 0,
        rest: serde_json::Map::default(),
    }
}

fn seam(text: &str) -> RefinerFn {
    let text = text.to_string();
    Box::new(move |_model, _system, _prompt| {
        let text = text;
        Box::pin(async move { Ok(text_assistant(&text)) })
    })
}

/// A refiner seam that rewrites the factory settings file mid-request
/// (the `/factory` flip during the model request), then returns the
/// plan authored under the pre-flip value.
fn flip_seam(settings: &Path, flipped: &'static str, reply: &'static str) -> RefinerFn {
    let settings = settings.to_path_buf();
    Box::new(move |_model, _system, _prompt| {
        std::fs::write(&settings, flipped).unwrap();
        Box::pin(async move { Ok(text_assistant(reply)) })
    })
}

fn test_model() -> Model {
    Model {
        id: "test".to_string(),
        name: "test".to_string(),
        api: "openai-completions".to_string(),
        provider: "test".to_string(),
        base_url: "https://example.invalid".to_string(),
        reasoning: false,
        thinking_level_map: None,
        input: vec![],
        cost: bh_types::ai::ModelCost {
            input: 0.0.into(),
            output: 0.0.into(),
            cache_read: 0.0.into(),
            cache_write: 0.0.into(),
        },
        context_window: 100_000,
        max_tokens: 8_000,
        max_tokens_explicit: false,
        featured: None,
        headers: None,
        compat: None,
    }
}

fn persisted_session(dir: &TempDir) -> SessionManager {
    let session_dir = dir.path().join("session");
    std::fs::create_dir_all(&session_dir).unwrap();
    let mut session = SessionManager::in_memory(dir.path());
    session.materialize_session_file(Some(session_dir));
    session
}

/// The local store a production session's digest context carries for a
/// materialized manager: the session's own artifact harness dir
/// (`<dir>/session-artifacts/<id>/harness`), the derivation
/// `create_session` wires — not the session dir itself.
fn local_store_for(manager: &SessionManager) -> PathBuf {
    crate::refinement::get_local_harness_state_dir(manager.get_session_artifact_dir().as_deref())
        .expect("a materialized manager always has an artifact dir")
}

/// Seed one memory entry into a harness store dir, the shape a prior
/// refinement wrote. `merge_harness_states` re-scopes by source store,
/// so the entry's scope field only names the store it was seeded into.
fn seed_store_memory(dir: &std::path::Path, id: &str, scope: HarnessScope) {
    let mut state = crate::refinement::empty_harness_state();
    state
        .entries
        .get_mut(&crate::refinement::RefinementKind::Memory)
        .unwrap()
        .insert(
            id.to_string(),
            crate::refinement::HarnessEntry {
                id: id.to_string(),
                kind: crate::refinement::RefinementKind::Memory,
                title: format!("Seeded {id} entry"),
                content: format!("Seeded {id} content"),
                path: "general".to_string(),
                scope: Some(scope),
                reference: serde_json::Map::default(),
                arguments: serde_json::Map::default(),
                metadata: serde_json::Map::default(),
                source: "agent".to_string(),
                created_at: "2026-11-16T00:00:00Z".to_string(),
                updated_at: "2026-11-16T00:00:00Z".to_string(),
                version: 1,
            },
        );
    crate::refinement::save_harness_state(dir, &state).unwrap();
}

fn user_message(text: &str) -> AgentMessage {
    AgentMessage::User(UserMessage {
        content: UserContent::Text(text.to_string()),
        timestamp: 0,
        rest: serde_json::Map::default(),
    })
}

#[tokio::test]
async fn disabling_refinements_blocks_planning_and_discards_in_flight_results() {
    let dir = TempDir::new().unwrap();
    let mut manager = persisted_session(&dir);
    manager
        .append_message(user_message("remember this"))
        .unwrap();
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    let settings = agent_dir.join("settings.json");
    std::fs::write(&settings, r#"{"harnessRefinements":false}"#).unwrap();
    let entries_before = session.lock().await.retained_entries().to_vec();
    let error = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        Box::new(|_, _, _| panic!("disabled refinement must not call the planner")),
        Some(&agent_dir),
    )
    .await
    .unwrap_err();
    assert!(error.to_string().contains("disabled"));
    std::fs::write(&settings, r#"{"harnessRefinements":true}"#).unwrap();
    let error = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("remember this")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::SelfRefine,
        flip_seam(
            &settings,
            r#"{"harnessRefinements":false}"#,
            r#"{"summary":"memory","edits":[{"action":"create","kind":"memory","id":"note","title":"Note","content":"Remember this"}]}"#,
        ),
        Some(&agent_dir),
    )
    .await
    .unwrap_err();
    assert!(error.to_string().contains("discarded"));
    assert_eq!(
        session.lock().await.retained_entries(),
        entries_before.as_slice()
    );
    assert!(!local_dir.join("harness_state.json").exists());
    assert!(!global_dir.exists());
}

/// A local refinement on a session without a local store refuses with the
/// TS wording (v0.9.8's persisted-session message) before any planner call.
#[tokio::test]
async fn a_local_refinement_without_a_local_store_refuses_with_the_ts_message() {
    let dir = TempDir::new().unwrap();
    let session = tokio::sync::Mutex::new(persisted_session(&dir));
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let error = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: dir.path().join("harness"),
            local_dir: None,
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        Box::new(|_, _, _| panic!("a refused local refinement must not call the planner")),
        None,
    )
    .await
    .unwrap_err();
    assert_eq!(
        error.to_string(),
        "Local harness refinement requires a persisted session; use global refinement instead."
    );
}

/// A session built without a harness digest context (`AgentSession::new`
/// is the only such constructor) refuses at the refinement entry points
/// instead of guessing a store pair.
#[tokio::test]
async fn a_session_without_a_digest_context_refuses_refinements() {
    let dir = TempDir::new().unwrap();
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let session = AgentSession::new(agent, persisted_session(&dir), Vec::new())
        .await
        .unwrap();
    let error = session
        .refine_with_refiner(
            &RefineOptions::default(),
            RefinementSource::User,
            &test_model(),
            seam(r#"{"summary":"bench","edits":[]}"#),
        )
        .await
        .unwrap_err();
    assert_eq!(
        error.to_string(),
        "refinement requires the session's harness digest context; this session was built without one"
    );
    // The background funnel refuses the same way.
    let error = session
        .start_refinement(
            RefineOptions::default(),
            RefinementSource::User,
            test_model(),
            None,
        )
        .await
        .unwrap()
        .unwrap_err();
    assert_eq!(
        error.to_string(),
        "refinement requires the session's harness digest context; this session was built without one"
    );
}

#[test]
fn refinement_messages_match_wire_shape() {
    let result = RefinementResult {
        id: "refine_1".to_string(),
        summary: "add memory".to_string(),
        rationale: "seen twice".to_string(),
        expected_outcome: "recall".to_string(),
        applied_edits: vec![],
        harness_state_path: String::new(),
        rollback_of: None,
        scope: Some(HarnessScope::Local),
    };
    let outcome = create_refinement_outcome_message(&result);
    assert_eq!(outcome.custom_type, "refinement_outcome");
    assert_eq!(
        outcome.content,
        UserContent::Text("Refinement complete: add memory".to_string())
    );
    assert!(outcome.display);
    let notice = create_refinement_notice_message(&result, RefinementSource::User);
    assert_eq!(notice.custom_type, "refinement_notice");
    assert!(!notice.display);
    assert_eq!(
        notice.content,
        UserContent::Text("[user-refinement]\n\nadd memory".to_string())
    );
}

#[test]
fn auto_refine_gates_resolve_the_ts_defaults_and_clamps() {
    assert_eq!(
        AutoRefineGates::from_settings(None),
        AutoRefineGates {
            enabled: true,
            turn_interval: 25,
            compact: true,
            cooldown_ms: 20 * 60 * 1000,
        }
    );
    let raw = crate::settings::AutoRefineSettings {
        enabled: Some(false),
        turn_interval: Some(0),
        compact: Some(false),
        cooldown_ms: Some(5),
    };
    assert_eq!(
        AutoRefineGates::from_settings(Some(&raw)),
        AutoRefineGates {
            enabled: false,
            turn_interval: 1,
            compact: false,
            cooldown_ms: 5,
        }
    );
}

#[test]
fn auto_refine_instructions_compose_the_ts_text() {
    let review = AutoRefineReview {
        should_refine: true,
        rationale: "reusable tactic".to_string(),
        instructions: Some("record it".to_string()),
    };
    assert_eq!(
        auto_refine_instructions("compact", &review),
        "Automatic refine review triggered by compact. Only create/update/delete local harness entries if there is clear evidence that should help this session continue. Prefer an empty edits array over speculative or one-off memories. Do not promote anything global unless explicitly requested. Reviewer rationale: reusable tactic

Reviewer instructions: record it"
    );
    let bare = AutoRefineReview {
        should_refine: true,
        rationale: "reusable tactic".to_string(),
        instructions: None,
    };
    assert_eq!(
        auto_refine_instructions("compact", &bare),
        "Automatic refine review triggered by compact. Only create/update/delete local harness entries if there is clear evidence that should help this session continue. Prefer an empty edits array over speculative or one-off memories. Do not promote anything global unless explicitly requested. Reviewer rationale: reusable tactic"
    );
}

#[tokio::test]
async fn factory_edits_in_a_refinement_respect_the_opt_in_gate() {
    // The host /refine flow funnels factory create edits through the
    // same opt-in gate as the kernel writers: while `factory.enabled`
    // is off, the edit refuses with the one exact disabled message
    // and nothing persists; enabled, the same proposal applies.
    let dir = TempDir::new().unwrap();
    let manager = persisted_session(&dir);
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    let reply = r#"{"summary":"sweep","edits":[{"action":"create","kind":"factory","id":"sweep","title":"Factory","content":"Sweep review.","arguments":{"machine":{"states":[{"id":"collect","entry":true,"subagent":"worker"}],"transitions":[]}}}]}"#;
    let disabled = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("do a thing twice")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        seam(reply),
        None,
    )
    .await
    .unwrap();
    assert!(!disabled.applied_edits[0].applied);
    assert_eq!(
        disabled.applied_edits[0].error.as_deref(),
        Some(crate::refinement::FACTORY_DISABLED_MESSAGE)
    );
    let state = load_harness_state(&local_dir, HarnessScope::Local);
    assert!(state.entries[&crate::refinement::RefinementKind::Factory].is_empty());
    // The user opts in: the same proposal applies, read live from the
    // agent dir's settings.json.
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    std::fs::write(
        agent_dir.join(crate::refinement::FACTORY_SETTINGS_FILE_NAME),
        r#"{"factory": {"enabled": true}}"#,
    )
    .unwrap();
    let enabled = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("do a thing twice")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        seam(reply),
        Some(&agent_dir),
    )
    .await
    .unwrap();
    assert!(enabled.applied_edits[0].applied);
    assert!(enabled.applied_edits[0].error.is_none());
    let state = load_harness_state(&local_dir, HarnessScope::Local);
    assert!(state.entries[&crate::refinement::RefinementKind::Factory].contains_key("sweep"));
}

#[tokio::test]
async fn factory_gate_decides_on_the_apply_time_setting_not_a_planning_snapshot() {
    // The opt-in re-reads immediately before the apply — after the
    // planning request — so a `/factory` flip during the model request
    // decides, not the value the plan was authored under: a plan
    // authored while enabled that lands after the setting turned off
    // refuses with the one exact disabled message and nothing
    // persists, and a plan authored while disabled that lands after
    // the opt-in applies.
    let dir = TempDir::new().unwrap();
    let manager = persisted_session(&dir);
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    let settings = agent_dir.join(crate::refinement::FACTORY_SETTINGS_FILE_NAME);
    let reply = r#"{"summary":"sweep","edits":[{"action":"create","kind":"factory","id":"sweep","title":"Factory","content":"Sweep review.","arguments":{"machine":{"states":[{"id":"collect","entry":true,"subagent":"worker"}],"transitions":[]}}}]}"#;
    // Authored while enabled; the request flips the setting off.
    std::fs::write(&settings, r#"{"factory": {"enabled": true}}"#).unwrap();
    let turned_off = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("do a thing twice")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        flip_seam(&settings, r#"{"factory": {"enabled": false}}"#, reply),
        Some(&agent_dir),
    )
    .await
    .unwrap();
    assert!(!turned_off.applied_edits[0].applied);
    assert_eq!(
        turned_off.applied_edits[0].error.as_deref(),
        Some(crate::refinement::FACTORY_DISABLED_MESSAGE)
    );
    let state = load_harness_state(&local_dir, HarnessScope::Local);
    assert!(state.entries[&crate::refinement::RefinementKind::Factory].is_empty());
    // Authored while disabled; the request opts in.
    std::fs::write(&settings, r#"{"factory": {"enabled": false}}"#).unwrap();
    let turned_on = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("do a thing twice")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        flip_seam(&settings, r#"{"factory": {"enabled": true}}"#, reply),
        Some(&agent_dir),
    )
    .await
    .unwrap();
    assert!(turned_on.applied_edits[0].applied);
    assert!(turned_on.applied_edits[0].error.is_none());
}

#[tokio::test]
async fn execute_refinement_persists_state_and_entries() {
    let dir = TempDir::new().unwrap();
    let mut manager = persisted_session(&dir);
    manager
        .append_message(user_message("do a thing twice"))
        .unwrap();
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    let reply = r#"{"summary":"note it","rationale":"repeated","expectedOutcome":"recall","edits":[{"action":"create","kind":"memory","id":"m1","title":"Tactic","content":"Use tactic A"}]}"#;
    let result = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("do a thing twice")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        seam(reply),
        None,
    )
    .await
    .unwrap();
    assert_eq!(result.applied_edits.len(), 1);
    assert!(result.applied_edits[0].applied);
    let state_path = Path::new(&result.harness_state_path);
    assert!(state_path.exists());
    let state = load_harness_state(&local_dir, HarnessScope::Local);
    assert!(state.entries[&crate::refinement::RefinementKind::Memory].contains_key("m1"));
    let entries = session.lock().await.get_all_entries().to_vec();
    assert_eq!(session_refinement_history(&entries).len(), 1);
    let custom_messages: Vec<&FileEntry> = entries
        .iter()
        .filter(|entry| {
            matches!(entry, FileEntry::CustomMessage { payload, .. }
                if payload.custom_type == REFINEMENT_OUTCOME_CUSTOM_TYPE
                    || payload.custom_type == REFINEMENT_NOTICE_CUSTOM_TYPE)
        })
        .collect();
    assert_eq!(custom_messages.len(), 2);
    let session = session.lock().await;
    let merged_history = crate::refinement::merge_refinement_history(
        &load_global_refinement_history(&global_dir),
        &session.refinement_history(),
    );
    assert_eq!(merged_history.len(), 1);
}

/// The failed rows stay live-indexed so the in-process history sees
/// the refinement.
#[tokio::test]
async fn audit_write_failure_reports_after_durable_edits() {
    let dir = TempDir::new().unwrap();
    let mut manager = persisted_session(&dir);
    // Bootstrap the flush rule: rows only persist after the first
    // assistant entry (persist_entry defers them until then).
    manager
        .append_message(AgentMessage::Assistant(text_assistant("seed")))
        .unwrap();
    let global_dir = dir.path().join("harness");
    let reply = r#"{"summary":"lesson","edits":[{"action":"create","kind":"memory","id":"m9","title":"Lesson","content":"durable"}]}"#;
    // Fail every session-file write: the path becomes a directory (the
    // harness stores live under a sibling dir and stay writable).
    let file = manager.get_session_file().unwrap().to_path_buf();
    std::fs::remove_file(&file).unwrap();
    std::fs::create_dir(&file).unwrap();
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let error = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("x")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        seam(reply),
        None,
    )
    .await
    .unwrap_err();
    assert!(
        error.to_string().contains("audit:"),
        "the audit error surfaces after the durable writes: {error:#}"
    );
    let state = load_harness_state(&local_dir, HarnessScope::Local);
    assert!(state.entries[&crate::refinement::RefinementKind::Memory].contains_key("m9"));
    let entries = session.lock().await.get_all_entries().to_vec();
    assert_eq!(session_refinement_history(&entries).len(), 1);
    assert!(entries.iter().any(|entry| matches!(entry,
        FileEntry::CustomMessage { payload, .. }
        if payload.custom_type == REFINEMENT_NOTICE_CUSTOM_TYPE)));
    assert!(
        serde_json::to_string(&agent.state().await.messages)
            .unwrap()
            .contains(REFINEMENT_NOTICE_CUSTOM_TYPE),
        "a committed edit remains visible to the model even when its audit write fails"
    );
}

fn oracle_fixture() -> String {
    let mut rows = vec![
        serde_json::json!({"type":"session","id":"s","version":3,"cwd":"/tmp","timestamp":"2026-01-01T00:00:00Z"}),
    ];
    let mut parent: Option<String> = None;
    for i in 0..5 {
        let id = format!("u{i}");
        rows.push(serde_json::json!({"type":"message","id":id,"parentId":parent,"message":{"role":"user","content":format!("hello {i}"),"timestamp":0}}));
        parent = Some(id);
    }
    rows.push(serde_json::json!({"type":"custom","id":"audit","parentId":parent,"customType":"beehive.refinement","data":{"id":"refine_0","summary":"seed","rationale":"seeded rationale","expectedOutcome":"seeded outcome","appliedEdits":[],"harnessStatePath":""}}));
    rows.into_iter().map(|row| row.to_string() + "\n").collect()
}

/// One captured refiner request.
#[derive(Debug, Clone, PartialEq)]
struct CapturedRequest {
    max_tokens: u64,
    system: &'static str,
    user: String,
}

/// Byte-identical across every extraction path; the leased-window leg
/// deletes the file first, so a hidden fallback fails.
#[tokio::test]
async fn refine_request_is_identical_across_extraction_paths() {
    use std::io::Write as _;
    let body = oracle_fixture();
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let mut captured: Vec<CapturedRequest> = Vec::new();
    for leg in ["full-reader", "windowed-leased", "windowed-unleased"] {
        let dir = TempDir::new().unwrap();
        let path = dir.path().join("session.jsonl");
        std::fs::write(&path, &body).unwrap();
        let mut session = if leg == "full-reader" {
            SessionManager::open(dir.path(), dir.path(), &path)
        } else {
            SessionManager::open_windowed(dir.path(), dir.path(), &path)
                .await
                .unwrap()
        };
        if leg == "windowed-leased" {
            session.set_append_ownership(crate::session::window::AppendOwnership::SessionLeaseHeld);
            // The served-path proof: removing the file cannot fail
            // the shared-window parts.
            std::fs::remove_file(&path).unwrap();
            let probe = session.refine_transcript_parts();
            probe.await.unwrap();
            std::fs::write(&path, &body).unwrap();
        }
        // Two distinct stores, the shape every production session
        // wires: the global store and the session's own local store
        // never share a directory. Each carries one seeded entry, so
        // a crossed read — the local half reading the global store —
        // changes the prompt this test compares.
        let global_harness_dir = dir.path().join("harness");
        let local_harness_dir = dir.path().join("local-harness");
        seed_store_memory(&global_harness_dir, "gseed", HarnessScope::Global);
        seed_store_memory(&local_harness_dir, "lseed", HarnessScope::Local);
        let parts = session.refine_transcript_parts();
        let crate::session::manager::RefineTranscriptParts {
            messages,
            refinement_history,
        } = parts.await.unwrap();
        let session = tokio::sync::Mutex::new(session);
        let captured_requests: std::sync::Arc<std::sync::Mutex<Vec<CapturedRequest>>> =
            std::sync::Arc::new(std::sync::Mutex::new(Vec::new()));
        let sink = std::sync::Arc::clone(&captured_requests);
        let reply = r#"{"summary":"bench","edits":[]}"#.to_string();
        let result = execute_refinement(
            &session,
            &agent,
            RefinementTranscript {
                messages: &messages,
                refinement_history: &refinement_history,
            },
            &RefinementStores {
                group: None,
                global_dir: global_harness_dir.clone(),
                local_dir: Some(local_harness_dir.clone()),
            },
            &test_model(),
            &RefineOptions::default(),
            RefinementSource::User,
            Box::new(move |model, system, prompt| {
                sink.lock().unwrap().push(CapturedRequest {
                    max_tokens: model.max_tokens,
                    system,
                    user: prompt,
                });
                let reply = reply;
                Box::pin(async move { Ok(text_assistant(&reply)) })
            }),
            None,
        )
        .await
        .unwrap_or_else(|error| panic!("'{leg}' leg failed: {error:#}"));
        assert!(result.applied_edits.is_empty());
        let got = captured_requests.lock().unwrap().clone();
        assert_eq!(got.len(), 1, "'{leg}' leg: exactly one refiner call");
        captured.push(got[0].clone());
    }
    for (a, b) in captured.iter().zip(captured.iter().skip(1)) {
        assert_eq!(
            a, b,
            "the refiner request diverged between extraction paths (the frozen surface)"
        );
    }
    assert!(
        captured[0].user.contains("[refine_0] seed"),
        "the fixture's audit history must appear in the prompt"
    );
    assert!(
        captured[0].user.contains("hello 4"),
        "the fixture's conversation must appear in the prompt"
    );
    assert!(
        captured[0].user.contains("global:gseed]"),
        "the planner read the global store: {}",
        captured[0].user
    );
    assert!(
        captured[0].user.contains("local:lseed]"),
        "the planner read the session's own local store: {}",
        captured[0].user
    );

    // The read-leg proof: the unleased window must serve an
    // out-of-band audit row.
    let dir = TempDir::new().unwrap();
    let path = dir.path().join("session.jsonl");
    std::fs::write(&path, &body).unwrap();
    let session = SessionManager::open_windowed(dir.path(), dir.path(), &path)
        .await
        .unwrap();
    let mut file = std::fs::OpenOptions::new()
        .append(true)
        .open(&path)
        .unwrap();
    file.write_all(
        br#"{"type":"custom","id":"oob-audit","parentId":"audit","customType":"beehive.refinement","data":{"id":"refine_oob","summary":"oob","rationale":"r","expectedOutcome":"o","appliedEdits":[],"harnessStatePath":""}}"#
    )
    .unwrap();
    file.write_all(b"\n").unwrap();
    drop(file);
    let parts = session.refine_transcript_parts();
    let crate::session::manager::RefineTranscriptParts {
        refinement_history, ..
    } = parts.await.unwrap();
    assert!(
        refinement_history
            .iter()
            .any(|item| item.id == "refine_oob"),
        "the unleased window must keep re-reading the file (out-of-band audit visible)"
    );
}

#[tokio::test]
async fn global_refinement_appends_history() {
    let dir = TempDir::new().unwrap();
    let manager = persisted_session(&dir);
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    let reply = r#"{"summary":"global lesson","edits":[{"action":"create","kind":"memory","id":"g1","title":"Lesson","content":"durable"}]}"#;
    let result = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("x")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions {
            global: true,
            ..Default::default()
        },
        RefinementSource::SelfRefine,
        seam(reply),
        None,
    )
    .await
    .unwrap();
    assert_eq!(result.scope, Some(HarnessScope::Global));
    let global_state = load_harness_state(&global_dir, HarnessScope::Global);
    assert!(global_state.entries[&crate::refinement::RefinementKind::Memory].contains_key("g1"));
    let history = load_global_refinement_history(&global_dir);
    assert_eq!(history.len(), 1);
    assert_eq!(history[0].id, result.id);
    let rolled = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions {
            global: true,
            rollback_id: Some(result.id.clone()),
            ..Default::default()
        },
        RefinementSource::User,
        seam("unused"),
        None,
    )
    .await
    .unwrap();
    assert_eq!(rolled.rollback_of.as_deref(), Some(result.id.as_str()));
    let global_state = load_harness_state(&global_dir, HarnessScope::Global);
    assert!(!global_state.entries[&crate::refinement::RefinementKind::Memory].contains_key("g1"));
}

#[tokio::test]
async fn group_refinement_writes_the_group_store_and_needs_a_group() {
    let dir = TempDir::new().unwrap();
    let manager = persisted_session(&dir);
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let labels = dir.path().join("agents-view-groups");
    std::fs::create_dir_all(&labels).unwrap();
    std::fs::write(labels.join("root-1"), "Effection").unwrap();
    let group_dir = crate::refinement::group::get_group_harness_state_dir(dir.path(), "Effection");
    let stores = |root: &str| RefinementStores {
        group: Some(GroupLookup {
            agent_dir: dir.path().to_path_buf(),
            root_session_id: root.to_string(),
        }),
        global_dir: dir.path().join("harness"),
        local_dir: Some(local_dir.clone()),
    };
    let reply = r#"{"summary":"project lesson","edits":[{"action":"create","kind":"memory","id":"p1","title":"Lesson","content":"project fact"}]}"#;
    let run = |root: &'static str| {
        let (session, agent, stores) = (&session, &agent, stores(root));
        async move {
            execute_refinement(
                session,
                agent,
                RefinementTranscript {
                    messages: &[user_message("x")],
                    refinement_history: &[],
                },
                &stores,
                &test_model(),
                &RefineOptions {
                    group: true,
                    ..Default::default()
                },
                RefinementSource::SelfRefine,
                seam(reply),
                None,
            )
            .await
        }
    };
    let result = run("root-1").await.unwrap();
    assert_eq!(result.scope, Some(HarnessScope::Group));
    let state = load_harness_state(&group_dir, HarnessScope::Group);
    assert!(state.entries[&crate::refinement::RefinementKind::Memory].contains_key("p1"));
    assert_eq!(load_global_refinement_history(&group_dir).len(), 1);
    assert!(run("ungrouped").await.is_err());
}

/// A rollback whose target recorded a different harness store than the
/// session's current one — a pre-split record (the old session-dir or
/// orphan agent-dir file) or another session's store — refuses and
/// names both files instead of applying the inverse to a store the
/// refinement never touched.
#[tokio::test]
async fn a_rollback_recorded_against_another_store_refuses_and_names_both() {
    let dir = TempDir::new().unwrap();
    let manager = persisted_session(&dir);
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    // The pre-upgrade local record: the session dir's harness store,
    // the derivation this change replaced.
    let legacy_local_store = dir.path().join("session").join("harness");
    let legacy_local = RefinementResult {
        id: "refine_legacy_local".to_string(),
        summary: "legacy local".to_string(),
        rationale: "legacy".to_string(),
        expected_outcome: "legacy".to_string(),
        applied_edits: vec![],
        harness_state_path: crate::refinement::get_harness_state_path(&legacy_local_store)
            .display()
            .to_string(),
        rollback_of: None,
        scope: Some(HarnessScope::Local),
    };
    // The pre-upgrade global record: the orphan file directly in the
    // agent dir.
    let legacy_global_store = dir.path().join("agent").join("harness_state.json");
    let legacy_global = RefinementResult {
        id: "refine_legacy_global".to_string(),
        summary: "legacy global".to_string(),
        rationale: "legacy".to_string(),
        expected_outcome: "legacy".to_string(),
        applied_edits: vec![],
        harness_state_path: legacy_global_store.display().to_string(),
        rollback_of: None,
        scope: Some(HarnessScope::Global),
    };
    let rollback = |rollback_id: &str, global: bool| RefineOptions {
        global,
        rollback_id: Some(rollback_id.to_string()),
        ..Default::default()
    };
    // The local arm: the current store is the session's artifact dir.
    let error = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[],
            refinement_history: std::slice::from_ref(&legacy_local),
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &rollback("refine_legacy_local", false),
        RefinementSource::User,
        seam("unused"),
        None,
    )
    .await
    .unwrap_err();
    assert!(
        error.to_string().contains(&legacy_local.harness_state_path),
        "the refusal names the recorded store: {error:#}"
    );
    assert!(
        error.to_string().contains(
            crate::refinement::get_harness_state_path(&local_dir)
                .display()
                .to_string()
                .as_str()
        ),
        "the refusal names the current store: {error:#}"
    );
    // The refusal stays true for both mismatch kinds: it names
    // another session's store (the fork-copied record) and drops
    // the pre-split-only claim that was false for that case.
    assert!(
        error.to_string().contains("another session's store"),
        "the refusal covers the fork-copied record: {error:#}"
    );
    assert!(
        !error
            .to_string()
            .contains("predates the store split and is no longer read"),
        "no claim that every recorded file predates the split: {error:#}"
    );
    assert!(
        !local_dir.join("harness_state.json").exists(),
        "the refusal happens before any write to the current store"
    );
    // The global arm: the current store is the agent dir's harness
    // dir, not the orphan file beside it.
    let error = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[],
            refinement_history: std::slice::from_ref(&legacy_global),
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &rollback("refine_legacy_global", true),
        RefinementSource::User,
        seam("unused"),
        None,
    )
    .await
    .unwrap_err();
    assert!(
        error
            .to_string()
            .contains(&legacy_global.harness_state_path),
        "the refusal names the recorded store: {error:#}"
    );
    assert!(
        error.to_string().contains(
            crate::refinement::get_harness_state_path(&global_dir)
                .display()
                .to_string()
                .as_str()
        ),
        "the refusal names the current store: {error:#}"
    );
    assert!(
        !global_dir.join("harness_state.json").exists(),
        "the refusal happens before any write to the current store"
    );
}

/// A rollback whose record spells the current store through a symlink
/// still applies: the recorded `harness_state_path` is the raw join
/// `save_harness_state` returned, so one store can carry two spellings
/// (a symlinked dir — the macOS `$TMPDIR` shape — or a relative one),
/// and the guard compares the real files, not the path strings.
#[tokio::test]
async fn a_rollback_recorded_through_a_re_spelled_store_still_applies() {
    let dir = TempDir::new().unwrap();
    let manager = persisted_session(&dir);
    let local_dir = local_store_for(&manager);
    let session = tokio::sync::Mutex::new(manager);
    let agent = Arc::new(Agent::new(AgentOptions::default()));
    let global_dir = dir.path().join("harness");
    // A real create through the session's own store.
    let reply = r#"{"summary":"note it","rationale":"repeated","expectedOutcome":"recall","edits":[{"action":"create","kind":"memory","id":"m1","title":"Tactic","content":"Use tactic A"}]}"#;
    let result = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[user_message("do a thing twice")],
            refinement_history: &[],
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions::default(),
        RefinementSource::User,
        seam(reply),
        None,
    )
    .await
    .unwrap();
    // The same store re-spelled through a symlink, the shape a
    // differently-resolved dir records.
    let linked_store = dir.path().join("linked-store");
    std::os::unix::fs::symlink(&local_dir, &linked_store).unwrap();
    let mut record = result;
    record.harness_state_path = crate::refinement::get_harness_state_path(&linked_store)
        .display()
        .to_string();
    let rolled = execute_refinement(
        &session,
        &agent,
        RefinementTranscript {
            messages: &[],
            refinement_history: std::slice::from_ref(&record),
        },
        &RefinementStores {
            group: None,
            global_dir: global_dir.clone(),
            local_dir: Some(local_dir.clone()),
        },
        &test_model(),
        &RefineOptions {
            rollback_id: Some(record.id.clone()),
            ..Default::default()
        },
        RefinementSource::User,
        seam("unused"),
        None,
    )
    .await
    .unwrap();
    assert_eq!(
        rolled.rollback_of.as_deref(),
        Some(record.id.as_str()),
        "the re-spelled record still rolls back: {rolled:#?}"
    );
    let state = load_harness_state(&local_dir, HarnessScope::Local);
    assert!(
        !state.entries[&crate::refinement::RefinementKind::Memory].contains_key("m1"),
        "the inverse Delete landed in the session's own store"
    );
}

/// The whole refinement flow with no running turn: prepare, then commit.
#[allow(clippy::too_many_arguments)] // mirrors `prepare_refinement`'s inputs
async fn execute_refinement(
    session: &tokio::sync::Mutex<SessionManager>,
    agent: &bh_agent::agent::Agent,
    transcript: RefinementTranscript<'_>,
    stores: &RefinementStores,
    model: &bh_types::ai::Model,
    options: &RefineOptions,
    source: RefinementSource,
    refine_call: crate::refinement::executor::RefinerFn,
    agent_dir: Option<&Path>,
) -> anyhow::Result<RefinementResult> {
    let ready = prepare_refinement(
        session,
        agent_dir,
        transcript,
        stores,
        model,
        options,
        refine_call,
    )
    .await?;
    Ok(commit_refinement(
        session,
        agent,
        ready,
        source,
        agent_dir,
        /*compaction_flight*/ None,
        &bh_agent::abort::AbortSignal::never(),
    )
    .await?
    .result)
}
