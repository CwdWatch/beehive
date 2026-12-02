//! Session-level /refine: message builders, history merge, and the
//! plan -> re-read -> apply -> persist flow.

use std::path::{Path, PathBuf};

use bh_types::ai::{UserContent, UserMessage};
use bh_types::session::{AgentMessage, CustomMessage, FileEntry};
use serde_json::json;

use super::model_usage::ModelUsage;
use super::AgentSession;
use crate::refinement::executor::{
    apply_refinement_plan, plan_refinement, review_auto_refine, AutoRefineReview,
    AutoRefineReviewContext, RefineOptions as CoreRefineOptions, RefinementPlan,
};
use crate::refinement::{
    append_global_refinement, format_refinement_notice_body, load_global_refinement_history,
    load_harness_state, merge_harness_states, HarnessScope, RefinementResult,
};
use crate::session::manager::SessionManager;

pub const REFINEMENT_AUDIT_CUSTOM_TYPE: &str = "beehive.refinement";
pub const REFINEMENT_OUTCOME_CUSTOM_TYPE: &str = "refinement_outcome";
/// Model-facing notice custom type (display=false).
pub const REFINEMENT_NOTICE_CUSTOM_TYPE: &str = "refinement_notice";

pub const AUTO_REFINE_COMPACT_REASON: &str = "compact";

/// The resolved auto-refine gates: the settings block with the product
/// defaults and clamps applied.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct AutoRefineGates {
    pub enabled: bool,
    pub turn_interval: u64,
    pub compact: bool,
    pub cooldown_ms: u64,
}

impl Default for AutoRefineGates {
    fn default() -> Self {
        Self {
            enabled: true,
            turn_interval: 25,
            compact: true,
            cooldown_ms: 20 * 60 * 1000,
        }
    }
}

impl AutoRefineGates {
    /// The interval clamps to at least 1.
    #[must_use]
    pub fn from_settings(raw: Option<&crate::settings::AutoRefineSettings>) -> Self {
        let Some(raw) = raw else {
            return Self::default();
        };
        let defaults = Self::default();
        Self {
            enabled: raw.enabled.unwrap_or(defaults.enabled),
            turn_interval: raw.turn_interval.unwrap_or(defaults.turn_interval).max(1),
            compact: raw.compact.unwrap_or(defaults.compact),
            cooldown_ms: raw.cooldown_ms.unwrap_or(defaults.cooldown_ms),
        }
    }
}

/// The instructions an approved review carries into the run.
#[must_use]
pub fn auto_refine_instructions(reason: &str, review: &AutoRefineReview) -> String {
    let detail = review
        .instructions
        .as_deref()
        .map_or_default(|instructions| {
            format!(
                "

Reviewer instructions: {instructions}"
            )
        });
    format!(
        "Automatic refine review triggered by {reason}. Only create/update/delete local harness entries if there is clear evidence that should help this session continue. Prefer an empty edits array over speculative or one-off memories. Do not promote anything global unless explicitly requested. Reviewer rationale: {}{detail}",
        review.rationale
    )
}

/// Who triggered a refinement.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum RefinementSource {
    Auto,
    User,
    SelfRefine,
}

impl RefinementSource {
    fn as_str(self) -> &'static str {
        match self {
            RefinementSource::Auto => "auto",
            RefinementSource::User => "user",
            RefinementSource::SelfRefine => "self",
        }
    }
}

/// One committed refinement: the result plus the live-context rows the
/// commit persisted (the TUI outcome row, then the model-facing notice
/// only when an edit applied), selected from the durable entries so
/// background reporters replay the persisted rows byte for byte.
#[derive(Debug)]
pub struct CommittedRefinement {
    pub result: RefinementResult,
    pub rows: Vec<CustomMessage>,
}

pub(crate) fn now_millis() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or_default(|duration| duration.as_millis() as u64)
}

#[must_use]
pub fn create_refinement_outcome_message(result: &RefinementResult) -> CustomMessage {
    let mut details = json!({
        "refinementId": result.id,
        "summary": result.summary,
        "scope": result.scope.unwrap_or(HarnessScope::Local),
        "edits": result.applied_edits,
    });
    if let (Some(rollback), Some(map)) = (result.rollback_of.clone(), details.as_object_mut()) {
        map.insert("rollbackOf".to_string(), json!(rollback));
    }
    CustomMessage {
        custom_type: REFINEMENT_OUTCOME_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(format!("Refinement complete: {}", result.summary)),
        display: true,
        details: Some(details),
        timestamp: now_millis(),
        rest: serde_json::Map::default(),
    }
}

/// Model-facing notice (display=false).
#[must_use]
pub fn create_refinement_notice_message(
    result: &RefinementResult,
    source: RefinementSource,
) -> CustomMessage {
    let mut details = json!({
        "refinementId": result.id,
        "summary": result.summary,
        "scope": result.scope.unwrap_or(HarnessScope::Local),
        "edits": result.applied_edits,
        "source": source.as_str(),
    });
    if let (Some(rollback), Some(map)) = (result.rollback_of.clone(), details.as_object_mut()) {
        map.insert("rollbackOf".to_string(), json!(rollback));
    }
    CustomMessage {
        custom_type: REFINEMENT_NOTICE_CUSTOM_TYPE.to_string(),
        content: UserContent::Text(format!(
            "[{}-refinement]\n\n{}",
            source.as_str(),
            format_refinement_notice_body(result)
        )),
        display: false,
        details: Some(details),
        timestamp: now_millis(),
        rest: serde_json::Map::default(),
    }
}

/// This run's live-context rows (the outcome, plus the notice only when any
/// edit applied), selected BY ID so interleaved runs never select each other's rows.
pub(crate) fn context_rows_by_ids(entries: &[FileEntry], ids: &[String]) -> Vec<CustomMessage> {
    entries
        .iter()
        .filter_map(|entry| {
            let id = entry.id()?;
            ids.iter()
                .position(|wanted| wanted == id)
                .map(|_| match entry {
                    FileEntry::CustomMessage { payload, .. } => {
                        crate::session::create_custom_message(payload, entry)
                    }
                    _ => unreachable!("refinement context rows are custom-message rows"),
                })
        })
        .collect()
}

/// Refinement history recorded in this session's JSONL entries.
#[must_use]
pub fn session_refinement_history(entries: &[FileEntry]) -> Vec<RefinementResult> {
    entries
        .iter()
        .filter_map(|entry| match entry {
            FileEntry::Custom { payload, .. }
                if payload.custom_type == REFINEMENT_AUDIT_CUSTOM_TYPE =>
            {
                payload
                    .data
                    .as_ref()
                    .and_then(|data| serde_json::from_value::<RefinementResult>(data.clone()).ok())
            }
            _ => None,
        })
        .collect()
}

/// The refinement stores, the same directory pair the kernel reads and the
/// harness digest renders: the global under the agent dir's harness path,
/// the local in the session's own artifact state. Refinement paths derive
/// their stores from the session's harness digest context.
#[derive(Debug, Clone)]
pub struct RefinementStores {
    /// Global harness state directory (`<agent dir>/harness`).
    pub global_dir: PathBuf,
    /// The session's own local harness state directory, when the session
    /// persists artifacts.
    pub local_dir: Option<PathBuf>,
}

impl From<&super::harness_digest::HarnessDigestContext> for RefinementStores {
    fn from(context: &super::harness_digest::HarnessDigestContext) -> Self {
        Self {
            global_dir: context.global_dir.clone(),
            local_dir: context.local_dir.clone(),
        }
    }
}

/// Strip display-only `local:`/`global:` prefixes from edit ids.
fn strip_display_prefixes(plan: RefinementPlan) -> RefinementPlan {
    let mut plan = plan;
    for edit in &mut plan.proposal.edits {
        if let Some(id) = &edit.id {
            if let Some(stripped) = id
                .strip_prefix("local:")
                .or_else(|| id.strip_prefix("global:"))
            {
                edit.id = Some(stripped.to_string());
            }
        }
    }
    plan
}

/// The transcript feeding the refinement planner: the conversation messages
/// plus the in-session refinement history (no owned copy of every entry).
pub struct RefinementTranscript<'a> {
    pub messages: &'a [AgentMessage],
    pub refinement_history: &'a [crate::refinement::RefinementResult],
}

/// Run the full refinement flow: plan (LLM or rollback), re-read the target
/// store, apply, persist state + history, and append the audit, outcome, and
/// notice entries to the session. `refine_call` performs the model request.
///
/// # Errors
///
/// Returns an error when a local refinement is requested on an unpersisted
/// session, when the refinement plan (LLM or rollback) fails, when applying
/// or persisting the refined harness state fails, or when appending the
/// audit, outcome, or notice entries fails.
///
/// `agent_dir` is the session's settings root: its settings.json holds
/// the `factory.enabled` opt-in (default off), re-read immediately before
/// the plan applies — after the (long) model request, never snapshotted
/// before it — so the gate decides on the CURRENT setting. While it is
/// off, factory create/update edits refuse with the one disabled message —
/// the same gate the kernel-side factory writers raise
/// (`rlm.factory.require_factory_enabled`), so a refinement cannot
/// author factories the user has not opted into. `None` (a session
/// without a wired agent dir) keeps the fail-closed disabled default.
// One refine funnel: the transcript, the store dirs, the model seam, the
// options, the source, and the resolved gates ride the same call
// (same style as the daemon's too_many_arguments seams).
#[allow(clippy::too_many_arguments)]
pub async fn execute_refinement(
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

/// Counts the refinement runs currently planning or committing — the
/// counter `refine.status` answers `in_flight` from. The guard spans a
/// run's whole body, so every source reports its flight at the one
/// shared start.
struct RefinementFlightGuard(std::sync::Arc<std::sync::atomic::AtomicUsize>);

impl RefinementFlightGuard {
    fn enter(in_flight: std::sync::Arc<std::sync::atomic::AtomicUsize>) -> Self {
        in_flight.fetch_add(1, std::sync::atomic::Ordering::AcqRel);
        Self(in_flight)
    }
}

impl Drop for RefinementFlightGuard {
    fn drop(&mut self) {
        self.0.fetch_sub(1, std::sync::atomic::Ordering::AcqRel);
    }
}

#[allow(clippy::too_many_arguments)]
pub(crate) async fn run_refinement(
    session: std::sync::Arc<tokio::sync::Mutex<SessionManager>>,
    agent: std::sync::Arc<bh_agent::agent::Agent>,
    compaction_flight: std::sync::Arc<tokio::sync::Mutex<()>>,
    refinements_in_flight: std::sync::Arc<std::sync::atomic::AtomicUsize>,
    cancel: bh_agent::abort::AbortSignal,
    agent_dir: Option<PathBuf>,
    options: RefineOptions,
    source: RefinementSource,
    model: bh_types::ai::Model,
    refine_call: crate::refinement::executor::RefinerFn,
    stores: RefinementStores,
) -> anyhow::Result<CommittedRefinement> {
    let _flight = RefinementFlightGuard::enter(refinements_in_flight);
    let ready = bh_agent::abort::race_with_abort(
        async {
            // The transcript's consumed artifacts are extracted under this first
            // lock straight from the retained rows: no second clone of the rows.
            let parts = session.lock().await.refine_transcript_parts();
            let crate::session::manager::RefineTranscriptParts {
                messages,
                refinement_history,
            } = parts.await?;
            prepare_refinement(
                &session,
                agent_dir.as_deref(),
                RefinementTranscript {
                    messages: &messages,
                    refinement_history: &refinement_history,
                },
                &stores,
                &model,
                &options,
                refine_call,
            )
            .await
        },
        &cancel,
    )
    .await??;
    commit_refinement(
        &session,
        &agent,
        ready,
        source,
        agent_dir.as_deref(),
        Some(&compaction_flight),
        &cancel,
    )
    .await
}

/// An ephemeral plan: no persistence or run reservation is held while planning.
pub(crate) struct ReadyRefinement {
    plan: RefinementPlan,
    core_options: CoreRefineOptions,
    baseline_state: crate::refinement::HarnessState,
    target_scope: HarnessScope,
    target_dir: PathBuf,
    global_harness_dir: PathBuf,
    settings: Option<crate::settings::SettingsManager>,
}

pub(crate) async fn prepare_refinement(
    session: &tokio::sync::Mutex<SessionManager>,
    agent_dir: Option<&Path>,
    transcript: RefinementTranscript<'_>,
    stores: &RefinementStores,
    model: &bh_types::ai::Model,
    options: &RefineOptions,
    refine_call: crate::refinement::executor::RefinerFn,
) -> anyhow::Result<ReadyRefinement> {
    let RefinementTranscript {
        messages,
        refinement_history,
    } = transcript;
    let (local_harness_dir, cwd) = {
        let session = session.lock().await;
        (stores.local_dir.clone(), session.get_cwd().to_path_buf())
    };
    // The live master gate decides before any harness load or plan request:
    // a disabled session never plans. The one settings construction rides
    // the ready refinement to the commit recheck; `enabled` reopens the
    // store live on each read, and a session without a wired agent dir
    // has no settings store to disable (mirrors the fail-open gate).
    let settings = match agent_dir.map(Path::to_path_buf) {
        Some(dir) => Some(
            tokio::task::spawn_blocking(move || {
                let settings = crate::settings::SettingsManager::create(&cwd, &dir);
                anyhow::ensure!(
                    super::refinement_gate::enabled(Some(&settings)),
                    "Harness refinements are disabled in /settings"
                );
                Ok::<_, anyhow::Error>(settings)
            })
            .await??,
        ),
        None => None,
    };
    let core_options = CoreRefineOptions {
        global: options.global,
        instructions: options.instructions.clone(),
        rollback_id: options.rollback_id.clone(),
    };
    let requested_scope = if options.global {
        HarnessScope::Global
    } else {
        HarnessScope::Local
    };
    // A local refinement needs the session's own harness state directory
    // (the digest context's `local_dir`): the per-session artifact store the
    // kernel and the digest read. Sessions without one — a pathless session —
    // refuse rather than write a store no digest ever shows.
    if options.rollback_id.is_none() && requested_scope == HarnessScope::Local {
        local_store_dir(local_harness_dir.as_deref())?;
    }
    // Planning state: global, or merged global+local for local refinements.
    let global_state = load_harness_state(&stores.global_dir, HarnessScope::Global);
    let planning_state = if requested_scope == HarnessScope::Global {
        global_state.clone()
    } else {
        let local_state = local_harness_dir
            .as_deref()
            .map(|dir| load_harness_state(dir, HarnessScope::Local));
        merge_harness_states(&global_state, local_state.as_ref())
    };
    let global = load_global_refinement_history(&stores.global_dir);
    let history = crate::refinement::merge_refinement_history(&global, refinement_history);
    // Baseline captured before the (slow) LLM pass, so concurrent kernel
    // writes are rejected instead of clobbered.
    let baseline_scope = options
        .rollback_id
        .as_ref()
        .and_then(|id| history.iter().find(|item| &item.id == id))
        .and_then(crate::refinement::infer_refinement_result_scope)
        .unwrap_or(requested_scope);
    let baseline_dir = match baseline_scope {
        HarnessScope::Global => stores.global_dir.clone(),
        HarnessScope::Local => local_store_dir(local_harness_dir.as_deref())?,
    };
    let baseline_state = load_harness_state(&baseline_dir, baseline_scope);

    let projected_messages = super::messages::project_tool_output_releases(messages);
    let mut plan = plan_refinement(
        projected_messages.as_ref(),
        &planning_state,
        &history,
        model,
        &core_options,
        refine_call,
    )
    .await?;
    plan = strip_display_prefixes(plan);

    let target_scope = plan.rollback_scope.unwrap_or(requested_scope);
    let target_dir = match target_scope {
        HarnessScope::Global => stores.global_dir.clone(),
        HarnessScope::Local => local_store_dir(local_harness_dir.as_deref())?,
    };
    // A rollback must land in the store its target actually wrote, named
    // by the recorded `harness_state_path`. A mismatch means the record
    // predates the store split (the orphan agent-dir file, the shared
    // sessions-root file) or belongs to another session; applying the
    // inverse to the current store would edit entries the refinement
    // never touched, so refuse and name both files. The recorded path is
    // the raw join `save_harness_state` returned, so the same store can
    // carry two spellings (a symlinked or relative dir): compare the
    // real files, keeping a spelling only when that side no longer
    // exists on disk.
    if let Some(rollback_id) = &core_options.rollback_id {
        if let Some(recorded) = history
            .iter()
            .find(|item| &item.id == rollback_id)
            .map(|item| item.harness_state_path.clone())
            .filter(|recorded| !recorded.is_empty())
        {
            let current = crate::refinement::get_harness_state_path(&target_dir);
            let recorded_store = crate::skills::loader::canonicalize_path(Path::new(&recorded));
            let current_store = crate::skills::loader::canonicalize_path(&current);
            if recorded_store != current_store {
                anyhow::bail!(
                    "Refinement {rollback_id} was recorded against the harness store {recorded}, \
                     not this session's current store {}; the rollback is refused rather than \
                     edit a store the refinement never touched. The recorded store is either a \
                     pre-split file nothing reads anymore or another session's store (a fork \
                     inherits its parent's records): edit or remove the entry by hand in the \
                     recorded store, or roll the refinement back from the session that wrote it",
                    current.display()
                );
            }
        }
    }
    Ok(ReadyRefinement {
        plan,
        core_options,
        baseline_state,
        target_scope,
        target_dir,
        global_harness_dir: stores.global_dir.clone(),
        settings,
    })
}

/// The local store dir for a scope that resolved local: a session without
/// one cannot apply or roll back a local refinement, so it refuses rather
/// than write a store no digest ever shows. The refusal keeps the TS
/// wording (v0.9.8 `agent-session.ts`): it names the user's real next step,
/// not the internal path the session lacks.
fn local_store_dir(local_dir: Option<&Path>) -> anyhow::Result<PathBuf> {
    local_dir.map(Path::to_path_buf).ok_or_else(|| {
        anyhow::anyhow!(
            "Local harness refinement requires a persisted session; use global refinement instead."
        )
    })
}

type RefinementCommitGuards<'a> = (
    tokio::sync::MutexGuard<'a, ()>,
    Option<tokio::sync::MutexGuard<'a, ()>>,
    tokio::sync::MutexGuard<'a, SessionManager>,
    crate::platform::lock_dir::LockDir,
);

async fn reserve_refinement_commit<'a>(
    session: &'a tokio::sync::Mutex<SessionManager>,
    agent: &'a bh_agent::agent::Agent,
    target_dir: &Path,
    compaction_flight: Option<&'a tokio::sync::Mutex<()>>,
) -> anyhow::Result<RefinementCommitGuards<'a>> {
    tokio::fs::create_dir_all(&target_dir).await?;
    // Lock the file the kernel locks: the real file behind a state
    // symlink, so both writers contend on one lock directory.
    let state_path = crate::refinement::resolved_state_file(
        &crate::refinement::get_harness_state_path(target_dir),
    );
    let mut attempts = 0;
    let guards = loop {
        let admission = agent.reserve_idle().await;
        let flight = match compaction_flight {
            Some(flight) => {
                if let Ok(guard) = flight.try_lock() {
                    Some(guard)
                } else {
                    drop(admission);
                    drop(flight.lock().await);
                    continue;
                }
            }
            None => None,
        };
        let Ok(session_guard) = session.try_lock() else {
            drop(flight);
            drop(admission);
            drop(session.lock().await);
            continue;
        };
        let path = state_path.clone();
        let lock = tokio::task::spawn_blocking(move || {
            crate::platform::lock_dir::LockDir::acquire_owned_retrying(
                &path,
                std::time::Duration::from_secs(10),
                1,
                std::time::Duration::ZERO,
            )
        })
        .await?;
        match lock {
            Ok(lock) => break (admission, flight, session_guard, lock),
            Err(error) if error.kind() == std::io::ErrorKind::WouldBlock => {
                drop(session_guard);
                drop(flight);
                drop(admission);
                attempts += 1;
                if attempts >= 50 {
                    return Err(error.into());
                }
                tokio::time::sleep(std::time::Duration::from_millis(20)).await;
            }
            Err(error) => return Err(error.into()),
        }
    };
    Ok(guards)
}

pub(crate) async fn commit_refinement(
    session: &tokio::sync::Mutex<SessionManager>,
    agent: &bh_agent::agent::Agent,
    ready: ReadyRefinement,
    source: RefinementSource,
    agent_dir: Option<&Path>,
    compaction_flight: Option<&tokio::sync::Mutex<()>>,
    cancel: &bh_agent::abort::AbortSignal,
) -> anyhow::Result<CommittedRefinement> {
    let ReadyRefinement {
        plan,
        core_options,
        baseline_state,
        target_scope,
        target_dir,
        global_harness_dir,
        settings,
    } = ready;
    let (_admission, _flight, mut session, lock) = bh_agent::abort::race_with_abort(
        reserve_refinement_commit(session, agent, &target_dir, compaction_flight),
        cancel,
    )
    .await??;
    bh_agent::abort::throw_if_aborted(cancel)?;
    // From this point the commit completes even if the session closes: dropping
    // planning is safe, dropping between the durable save and audit append is not.
    // The factory opt-in resolves HERE — immediately before the apply,
    // after the planning request — so a setting that changed during the
    // request (`/factory off` mid-plan) decides, not a snapshot captured
    // before it. The read rides `spawn_blocking` so the settings I/O
    // never blocks the async runtime worker. A session without a wired
    // agent dir keeps the fail-closed disabled default, and a panicked
    // read task reads as disabled — the same fail-closed leniency as
    // `factory_enabled` itself.
    let factory_enabled = match agent_dir {
        Some(agent_dir) => {
            let agent_dir = agent_dir.to_path_buf();
            tokio::task::spawn_blocking(move || crate::refinement::factory_enabled(&agent_dir))
                .await
                .unwrap_or(false)
        }
        None => false,
    };
    let (mut result, state_path) = tokio::task::spawn_blocking(move || {
        // The apply-time recheck: a toggle-off during the (slow) planning
        // request discards the plan here — after the lock, before any load,
        // apply, or save, so nothing persists and no rows append.
        anyhow::ensure!(
            super::refinement_gate::enabled(settings.as_ref()),
            "Harness refinements were disabled during planning; the result was discarded"
        );
        let mut state = load_harness_state(&target_dir, target_scope);
        let result = apply_refinement_plan(
            &mut state,
            plan,
            &core_options,
            Some(baseline_state),
            factory_enabled,
        );
        lock.ensure_owned()?;
        let state_path = crate::refinement::save_harness_state(&target_dir, &state)?;
        Ok::<_, anyhow::Error>((result, state_path))
    })
    .await
    .map_err(|error| anyhow::anyhow!("refinement harness update task failed: {error}"))??;
    result.harness_state_path = state_path.to_string_lossy().to_string();
    let history_write = if target_scope == HarnessScope::Global {
        append_global_refinement(&global_harness_dir, &result).err()
    } else {
        None
    };
    // The audit append is attempted first; a failed write is caught (the row
    // stays live-indexed) and the audit error surfaces only after the outcome
    // records — the user's view and the durable stores do not diverge.
    let (_, audit_write) = session.append_custom_entry_retained(
        REFINEMENT_AUDIT_CUSTOM_TYPE,
        Some(serde_json::to_value(&result)?),
    );
    // Outcome for the TUI; notice for the model (only when edits applied).
    let outcome = create_refinement_outcome_message(&result);
    let (outcome_id, outcome_write) = session.append_custom_message_retained(
        &outcome.custom_type,
        outcome.content.clone(),
        outcome.display,
        outcome.details.clone(),
    );
    let mut context_row_ids = vec![outcome_id];
    let mut notice_write = None;
    if result.applied_edits.iter().any(|edit| edit.applied) {
        let notice = create_refinement_notice_message(&result, source);
        let (notice_id, error) = session.append_custom_message_retained(
            &notice.custom_type,
            notice.content.clone(),
            notice.display,
            notice.details.clone(),
        );
        notice_write = error;
        context_row_ids.push(notice_id);
    }
    let rows = context_rows_by_ids(session.retained_entries(), &context_row_ids);
    let loop_rows = rows
        .iter()
        .filter_map(|row| super::session_message_to_loop(&AgentMessage::Custom(row.clone())))
        .collect();
    agent.append_messages(loop_rows).await;
    let failures: Vec<String> = [
        (
            "global history",
            history_write.map(|error| error.to_string()),
        ),
        ("audit", audit_write.map(|error| error.to_string())),
        ("outcome", outcome_write.map(|error| error.to_string())),
        ("notice", notice_write.map(|error| error.to_string())),
    ]
    .into_iter()
    .filter_map(|(store, error)| error.map(|error| format!("{store}: {error}")))
    .collect();
    if !failures.is_empty() {
        anyhow::bail!(
            "refinement applied but records were not persisted: {}",
            failures.join("; ")
        );
    }
    Ok(CommittedRefinement { result, rows })
}

/// `/refine` request options (session layer).
#[derive(Debug, Default, Clone)]
pub struct RefineOptions {
    pub global: bool,
    pub instructions: Option<String>,
    pub rollback_id: Option<String>,
}

/// The compact-trigger round's resolution: decline, deferred behind an
/// active agent turn, or ran.
pub(crate) enum AutoRefineRound {
    /// No refinement ran; the caller stamps the review cooldown.
    Declined,
    /// Approved mid-stream: the review is retained and the next serviced
    /// boundary runs it.
    Deferred(AutoRefineReview),
    /// The refinement ran.
    Ran(RefinementResult),
}

/// The refiner model call on the session model, with the merged request
/// headers (the team header) the session's own requests send.
pub(super) async fn session_refiner_call(
    auxiliary: Option<super::auxiliary_model::AuxiliaryModelContext>,
    model: &bh_types::ai::Model,
    api_key: Option<String>,
    session_id: String,
) -> anyhow::Result<crate::refinement::executor::RefinerFn> {
    let (api_key, headers) = match auxiliary {
        Some(context) => {
            let model = model.clone();
            let routed = tokio::task::spawn_blocking(move || {
                super::auxiliary_model::session_fallback_with_headers(&context, &model, api_key)
            })
            .await?;
            (routed.api_key, routed.headers)
        }
        None => (api_key, None),
    };
    Ok(default_refiner_call(api_key, headers, session_id))
}

/// The billed refiner seam for the background runs: the reply's usage row
/// records at reply time — the planning call holds no session lock, and a
/// resolved bill persists even when its caller is aborted or dropped
/// mid-commit (the same resolved-bill guarantee `record_model_usage` gives
/// the blocking arm).
pub(crate) fn recorded_refiner_call(
    call: crate::refinement::executor::RefinerFn,
    source: &'static str,
    session: std::sync::Arc<tokio::sync::Mutex<SessionManager>>,
    usage_store: std::sync::Arc<dyn super::rlm_usage::RlmChildUsageStore>,
) -> crate::refinement::executor::RefinerFn {
    Box::new(move |model, system_prompt, prompt| {
        let reply = call(model, system_prompt, prompt);
        let session = std::sync::Arc::clone(&session);
        let usage_store = std::sync::Arc::clone(&usage_store);
        Box::pin(async move {
            let reply = reply.await?;
            // The task owns the resolved bill before the first await. Dropping
            // its JoinHandle detaches the append instead of dropping the bill.
            if let Some(usage) = ModelUsage::of_reply(source, &reply) {
                let recording = tokio::spawn(async move {
                    let session_id = session.lock().await.get_session_id().to_string();
                    if let Err(error) = usage_store.append_model_usage(session_id, usage).await {
                        eprintln!("bh-core: model usage row not persisted: {error}");
                    }
                });
                if let Err(error) = recording.await {
                    eprintln!("bh-core: model usage recording task failed: {error}");
                }
            }
            Ok(reply)
        })
    })
}

#[allow(clippy::too_many_arguments)]
async fn review_compact_refinement(
    session: &std::sync::Arc<tokio::sync::Mutex<SessionManager>>,
    branch_state: &std::sync::Mutex<super::auto_refine_trigger::CompactAutoRefineState>,
    auxiliary: Option<super::auxiliary_model::AuxiliaryModelContext>,
    usage_store: std::sync::Arc<dyn super::rlm_usage::RlmChildUsageStore>,
    model: &bh_types::ai::Model,
    api_key: Option<String>,
    stores: &RefinementStores,
    turns_since_last_review: u32,
    branch_version: u64,
) -> anyhow::Result<Option<AutoRefineReview>> {
    // The review reads the same planning inputs the run plans
    // against, extracted under this lock from the retained rows.
    let (parts, merged_state, history, session_id) = {
        let session = session.lock().await;
        let local_state = stores
            .local_dir
            .as_deref()
            .map(|dir| load_harness_state(dir, HarnessScope::Local));
        let global_state = load_harness_state(&stores.global_dir, HarnessScope::Global);
        (
            session.refine_transcript_parts(),
            merge_harness_states(&global_state, local_state.as_ref()),
            load_global_refinement_history(&stores.global_dir),
            session.get_session_id().to_string(),
        )
    };
    // Refinement deliberately reviews historical messages; await the
    // transcript parts after releasing the session mutex.
    let crate::session::manager::RefineTranscriptParts {
        messages,
        refinement_history: session_history,
    } = parts.await?;
    let history = crate::refinement::merge_refinement_history(&history, &session_history);
    let projected_messages = super::messages::project_tool_output_releases(&messages);
    let review = review_auto_refine(
        projected_messages.as_ref(),
        &merged_state,
        &history,
        model,
        &AutoRefineReviewContext {
            reason: AUTO_REFINE_COMPACT_REASON.to_string(),
            turns_since_last_review,
        },
        recorded_refiner_call(
            session_refiner_call(auxiliary, model, api_key, session_id).await?,
            "refine_review",
            std::sync::Arc::clone(session),
            usage_store,
        ),
    )
    .await?;
    if !review.should_refine {
        return Ok(None);
    }
    // A branch move (or a replacement teardown's discard) bumped the version
    // while the review's model call was in flight — the approval belongs to
    // the abandoned conversation, so the refinement run never starts.
    if branch_state
        .lock()
        .expect("compact auto-refine state lock")
        .branch_version
        != branch_version
    {
        return Ok(None);
    }
    Ok(Some(review))
}

/// The refusal for a session built without a harness digest context: it has
/// no store pair to read or write, so every refinement entry point errors
/// instead of guessing a directory.
pub(crate) fn refinement_stores_missing_error() -> anyhow::Error {
    anyhow::anyhow!(
        "refinement requires the session's harness digest context; this session was built without one"
    )
}

impl AgentSession {
    /// The refinement stores: the session's harness digest context's store
    /// pair, the same directories the kernel reads and the digest renders.
    /// Every refinement entry point on the session derives its stores here.
    ///
    /// # Errors
    ///
    /// Errors when the session was built without a harness digest context;
    /// engine-built sessions always carry one.
    pub(crate) fn refinement_stores(&self) -> anyhow::Result<RefinementStores> {
        self.harness_digest
            .as_ref()
            .map(RefinementStores::from)
            .ok_or_else(refinement_stores_missing_error)
    }

    /// The compact-trigger review: an LLM call over the conversation, the
    /// merged harness state, and the refinement history. `Ok(None)` is the
    /// decline; `Ok(Some(review))` a fresh approval.
    ///
    /// # Errors
    ///
    /// Returns an error when the conversation history cannot be read or
    /// when the review request fails; a decline is `Ok(None)`.
    ///
    /// # Panics
    ///
    /// Panics if the billed-call slot's mutex is poisoned.
    pub async fn review_compact_auto_refine(
        &self,
        model: &bh_types::ai::Model,
        api_key: Option<String>,
        turns_since_last_review: u32,
        branch_version: u64,
    ) -> anyhow::Result<Option<AutoRefineReview>> {
        if !self.harness_refinements_enabled() {
            return Ok(None);
        }
        let stores = self.refinement_stores()?;
        bh_agent::abort::race_with_abort(
            review_compact_refinement(
                &self.session,
                &self.compact_auto_refine,
                self.auxiliary_model.clone(),
                std::sync::Arc::clone(&self.usage_store),
                model,
                api_key,
                &stores,
                turns_since_last_review,
                branch_version,
            ),
            &self.refinement_signal(),
        )
        .await?
    }

    /// Review a compacted conversation and plan its refinement in the background.
    /// The returned task follows the same disposal and full-run commit boundary
    /// as [`Self::start_refinement`].
    pub fn start_auto_refine_after_compaction(
        &self,
        model: bh_types::ai::Model,
        api_key: Option<String>,
        turns_since_last_review: u32,
        branch_version: u64,
    ) -> tokio::task::JoinHandle<anyhow::Result<Option<CommittedRefinement>>> {
        let session = self.session.clone();
        let agent = self.agent.clone();
        let flight = self.compaction_flight.clone();
        let in_flight = self.refinements_in_flight.clone();
        let branch_state = self.compact_auto_refine.clone();
        let auxiliary = self.auxiliary_model.clone();
        let agent_dir = self.agent_dir.clone();
        let usage_store = std::sync::Arc::clone(&self.usage_store);
        let cancel = self.refinement_signal();
        let Ok(stores) = self.refinement_stores() else {
            return tokio::spawn(async { Err(refinement_stores_missing_error()) });
        };
        tokio::spawn(async move {
            let Some(review) = bh_agent::abort::race_with_abort(
                review_compact_refinement(
                    &session,
                    &branch_state,
                    auxiliary.clone(),
                    std::sync::Arc::clone(&usage_store),
                    &model,
                    api_key.clone(),
                    &stores,
                    turns_since_last_review,
                    branch_version,
                ),
                &cancel,
            )
            .await??
            else {
                return Ok(None);
            };
            let options = RefineOptions {
                global: false,
                instructions: Some(auto_refine_instructions(
                    AUTO_REFINE_COMPACT_REASON,
                    &review,
                )),
                rollback_id: None,
            };
            let session_id = session.lock().await.get_session_id().to_string();
            let refiner = session_refiner_call(auxiliary, &model, api_key, session_id).await?;
            let refiner = recorded_refiner_call(refiner, "refine", session.clone(), usage_store);
            run_refinement(
                session,
                agent,
                flight,
                in_flight,
                cancel,
                agent_dir,
                options,
                RefinementSource::Auto,
                model,
                refiner,
                stores,
            )
            .await
            .map(Some)
        })
    }

    /// The approved review's refinement run; the result consumes the
    /// review.
    pub(crate) async fn run_approved_refine(
        &self,
        review: &AutoRefineReview,
        model: &bh_types::ai::Model,
        api_key: Option<String>,
        cancel: bh_agent::abort::AbortSignal,
    ) -> anyhow::Result<RefinementResult> {
        let stores = self.refinement_stores()?;
        let options = RefineOptions {
            global: false,
            instructions: Some(auto_refine_instructions(AUTO_REFINE_COMPACT_REASON, review)),
            rollback_id: None,
        };
        let refiner = session_refiner_call(
            self.auxiliary_model.clone(),
            model,
            api_key,
            self.session_id().await,
        )
        .await?;
        let refiner = recorded_refiner_call(
            refiner,
            "refine",
            self.session.clone(),
            self.usage_store.clone(),
        );
        run_refinement(
            self.session.clone(),
            self.agent.clone(),
            self.compaction_flight.clone(),
            self.refinements_in_flight.clone(),
            cancel,
            self.agent_dir.clone(),
            options,
            RefinementSource::Auto,
            model.clone(),
            refiner,
            stores,
        )
        .await
        .map(|committed| committed.result)
    }
}

/// The default model seam over bh-ai completion.
#[must_use = "the refiner call does nothing until it is invoked"]
pub fn default_refiner_call(
    api_key: Option<String>,
    headers: Option<std::collections::BTreeMap<String, String>>,
    session_id: String,
) -> crate::refinement::executor::RefinerFn {
    Box::new(move |model, system_prompt, prompt| {
        Box::pin(async move {
            let context = bh_types::ai::Context {
                system_prompt: Some(system_prompt.to_string()),
                messages: vec![bh_types::ai::Message::User(UserMessage {
                    content: UserContent::Text(prompt),
                    timestamp: 0,
                    rest: serde_json::Map::default(),
                })],
                tools: None,
            };
            let mut stream_options =
                bh_ai::types::SimpleStreamOptions::from_base(bh_ai::types::StreamOptions {
                    api_key,
                    headers: headers.map(|headers| headers.into_iter().collect()),
                    session_id: Some(session_id),
                    // One-off prompts ride SSE: they keep the conversation id (cache key,
                    // opencode routing) but never take or replace the session's Codex
                    // WebSocket and its continuation.
                    transport: Some(bh_ai::types::Transport::Sse),
                    ..Default::default()
                });
            stream_options.reasoning = bh_types::ai::minimum_reasoning(&model);
            Ok(bh_ai::complete_simple(&model, &context, Some(stream_options)).await?)
        })
    })
}

#[cfg(test)]
mod tests;
