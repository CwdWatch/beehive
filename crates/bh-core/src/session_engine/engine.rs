//! `SessionEngine` assembly: build a running agent session from a config.
//! The session subscribes persistence listeners on the caller's reactor, so
//! `create_session` is async.

use std::path::PathBuf;
use std::sync::Arc;

use bh_agent::agent::AgentInitialState;
use bh_agent::stream::StreamFn;
use bh_agent::types::{Model, ThinkingLevel};
use bh_types::ai::PYTHON_TOOL_NAME;

use crate::resources::{load_resources, ResourceLoaderOptions};
use crate::session::manager::SessionManager;
use crate::skills::PromptTemplate;

use super::{AgentSession, PromptOptions, PromptOutcome};

mod assemble;
mod boot;

/// Everything needed to assemble a session.
#[derive(Default)]
pub struct SessionEngineConfig {
    pub cwd: PathBuf,
    pub agent_dir: PathBuf,
    pub model: Option<Model>,
    pub thinking_level: Option<ThinkingLevel>,
    pub stream_fn: Option<StreamFn>,
    pub tools: Vec<Arc<dyn bh_agent::types::AgentTool>>,
    pub custom_system_prompt: Option<String>,
    /// Explicit append-system-prompt sources from the host; overrides file discovery.
    pub prompt_guidelines: Vec<String>,
    pub generic_mcp_servers: Vec<String>,
    pub allow_recursion: Option<bool>,
    /// In-memory when None.
    pub session_manager: Option<SessionManager>,
    /// Merged over the built-in goal/heartbeat registrations.
    pub extra_host_handlers: Option<crate::kernel::shared::HostRequestHandlers>,
    /// Conversation-log path for the system prompt when the caller owns
    /// persistence outside the session manager.
    pub conversation_log_path: Option<PathBuf>,
    pub additional_skill_paths: Vec<String>,
    pub additional_prompt_paths: Vec<String>,
    pub extra_builtin_skill_overrides: Vec<String>,
    pub rlm_subagent_host: Option<Arc<dyn super::rlm_host::RlmSubagentHost>>,
    pub rlm_usage_store: Option<Arc<dyn super::rlm_usage::RlmChildUsageStore>>,
    /// The daemon-owned agent inbox whose `rlm.inbox.read`/`rlm.inbox.count`
    /// host requests register when supplied; daemonless embeddings pass
    /// `None` and keep their direct notice-row steering.
    pub inbox: Option<Arc<super::inbox::SessionInbox>>,
    /// Announces every accepted `rlm.progress.note`; `None` keeps the store
    /// the only surface.
    pub progress_note_emit: Option<super::rlm_host::RlmProgressNoteEmit>,
    /// The session's depth in the RLM recursion tree (0 for top-level
    /// sessions); gates the `refine.*` host requests.
    pub rlm_depth: Option<u32>,
    /// Whether this session is a factory state's child (its spawn carried a
    /// factory run tag); selects the child prompt's factory line.
    pub factory_child: bool,
    /// Whether the session runs without a daemon: nothing outside the
    /// session itself (no scheduler, no bash-completion wake) starts a
    /// turn. Set explicitly by the embedding; print sessions are
    /// daemonless with or without an inline-subagent host, daemon
    /// workers are not.
    pub daemonless: bool,
    /// The full registry model (input modalities for `model.info`); the
    /// engine derives minimal facts from `model` when absent.
    pub model_info: Option<bh_types::ai::Model>,
    /// Session telemetry wiring (the telemetry client + execution mode). `None`
    /// (opt-out) installs nothing; non-depth-0 sessions never install.
    pub telemetry: Option<super::telemetry::TelemetryWiring>,
    /// Invoked at the goal pause/clear/start command sites and after a
    /// kernel `goal.complete` settles the goal.
    pub queued_goal_context_purge: Option<super::runtime::QueuedGoalContextPurge>,
    /// `true` while a steering-lane action is queued or mid-selection: the
    /// running turn stops at the next boundary and the queued steer delivers.
    pub queued_steering_probe: Option<std::sync::Arc<dyn Fn() -> bool + Send + Sync>>,
    /// Embedding-owned turn boundary, consulted after queued steering.
    /// Returning true yields the run; the embedding owns any continuation.
    pub should_stop_after_turn: Option<bh_agent::agent_loop::ShouldStopAfterTurnFn>,
    /// `None` keeps the TS default ("one-at-a-time").
    pub steering_mode: Option<bh_agent::agent::QueueMode>,
    pub follow_up_mode: Option<bh_agent::agent::QueueMode>,
    /// Boot the kernel in the background at creation, depth-0 gated; boot
    /// failures surface on the next `ensure()`.
    pub prewarm_ipython_kernel: Option<bool>,
    /// The kernel restores its snapshot only after this resolves: a replaced engine
    /// sharing the session's artifact dir flushes its final snapshot first.
    pub kernel_ready_gate: Option<crate::kernel::provisioner::KernelReadyGate>,
    /// Fires when the kernel's last live background `bash()` handle
    /// settles; `None` installs nothing.
    pub on_background_work_settled: Option<crate::kernel::shared::BackgroundWorkSettledCallback>,
    /// The daemonless kernel-notice wake (TS `resumeIfIdle`): with it
    /// the engine registers the `bash.completed`/`bash.consumed`/
    /// `factory.progress` handlers whose in-process sinks steer the notice
    /// row onto the session's agent and fire the wake. `None` installs nothing —
    /// the daemon keeps its worker-lane sinks via the extra handlers.
    pub bash_notice_wake: Option<super::bash_notices::BashNoticeWake>,
    /// An externally owned MCP manager: the engine adopts it instead of
    /// building its own, so ACP-admitted servers reach the prompt's MCP gating.
    pub mcp_manager: Option<std::sync::Arc<std::sync::Mutex<crate::mcp::McpManager>>>,
    /// The kernel's `rlm_heartbeat.*` host requests write and read this
    /// embedding-owned store instead of the engine-private `cron-jobs.json`.
    pub cron_store: Option<super::runtime_wiring::KernelCronWiring>,
    /// The image-model routing host seam: the headless surfaces install
    /// theirs; the daemon worker stays `None` (its dispatch owns routing).
    pub image_model_router: Option<super::image_model_routing::ImageModelRouter>,
    /// The session's semantic-edge identity (TS
    /// `semanticEdgeLedgerPath` + `semanticParentSessionId` +
    /// `semanticSpawnedByRequestId`): the recorder's ledger location and
    /// spawn provenance. `None` keeps the session off the ledger (no
    /// request ids on the wire).
    pub semantic_edges: Option<super::semantic_edges::SemanticEdgeIdentity>,
    pub on_late_sent_agent_message: Option<crate::tools::ipython::LateSentAgentMessageHandler>,
}

pub struct SessionEngine {
    pub session: AgentSession,
    pub skills: Vec<crate::skills::Skill>,
    /// Skill-loading diagnostics; the connection resource snapshot
    /// surfaces them.
    pub skill_diagnostics: Vec<crate::skills::ResourceDiagnostic>,
    pub prompt_templates: Vec<PromptTemplate>,
    pub agents_files: Vec<crate::resources::ContextFile>,
    pub system_prompt: String,
    /// The same instance the kernel `goal.*` host handlers reach, so `/goal`
    /// and `goal.complete()` observe one state machine.
    pub goal_driver: std::sync::Arc<tokio::sync::Mutex<super::goal_driver::GoalDriver>>,
    /// `/goal` pause/clear/start and the kernel's `goal.complete` withdraw
    /// queued goal-context turns through it; `None` when no queue.
    pub queued_goal_context_purge: Option<super::runtime::QueuedGoalContextPurge>,
    /// Auth gating and the source the `mcp.*` kernel host handlers resolve
    /// against; `replace_acp_mcp_servers` reaches it through this handle.
    pub mcp_manager: std::sync::Arc<std::sync::Mutex<crate::mcp::McpManager>>,
    pub turn_boundary: std::sync::Arc<super::turn_boundary::TurnBoundaryRequests>,
    /// `None` when telemetry is disabled or the session is not depth 0.
    pub telemetry: Option<std::sync::Arc<super::telemetry::SessionTelemetry>>,
    /// The kernel `rlm.spawn` handler registers spawn targets into it; the
    /// embedding wires the child-observation sink onto it after the build.
    pub rlm_usage: std::sync::Arc<super::rlm_usage::RlmChildUsageAttributions>,
    /// The factory host bridge (`/factory` view lane): the daemon/TUI
    /// request surface over the kernel's factory runs, built from the
    /// session facts captured in `create_session` (the #3184 capture
    /// pattern) and reached through [`SessionEngine::factory_activity`].
    pub factory_host: super::factory_host::FactoryHost,
    /// The progress-note store the `rlm.progress.note` handler throttles
    /// into; the embedding mirrors the Arc for sync reads.
    pub rlm_progress_notes: std::sync::Arc<super::rlm_host::RlmProgressNotes>,
    /// The session's kernel provisioner. The engine is the STRONG owner on
    /// purpose: the `ipython` tool on the agent and the compaction
    /// kernel-state probe on the session hold weak references, because the
    /// kernel's host handlers reach back into the session (goal state,
    /// turn-boundary requests) — a strong edge anywhere on that return path
    /// loops the graph and keeps a dropped session's kernel process alive
    /// until the process exits.
    pub(crate) provisioner: std::sync::Arc<crate::kernel::provisioner::IpythonKernelProvisioner>,
    /// Retained tool-output snapshot, updated incrementally as results land
    /// and eagerly rebuilt when the live transcript is replaced.
    tool_output_stats: std::sync::Arc<std::sync::RwLock<super::ToolOutputStats>>,
}

/// Skill overrides for built-in integrations the user is not logged into,
/// plus the enabled persistent generic servers.
async fn mcp_gating(
    settings: &crate::settings::SettingsManager,
    agent_dir: std::path::PathBuf,
) -> anyhow::Result<(Vec<String>, Vec<String>, crate::mcp::McpManager)> {
    let global_settings = settings.global_settings().clone();
    // The MCP manager snapshots auth with a blocking lock; run it off the
    // async runtime.
    tokio::task::spawn_blocking(move || crate::resources::mcp_gating(&global_settings, &agent_dir))
        .await
        .map_err(|error| anyhow::anyhow!("MCP gating task failed: {error}"))
}

/// Assemble a session: load resources, build the system prompt, and start the
/// loop with persistence wiring.
///
/// # Errors
///
/// Returns an error when the MCP gating task fails, when session resources
/// cannot be loaded, or when the runtime bootstrap fails.
///
/// # Panics
///
/// Panics if the MCP manager mutex is poisoned while wiring telemetry
/// reporting.
pub async fn create_session(mut config: SessionEngineConfig) -> anyhow::Result<SessionEngine> {
    let cwd = config.cwd.clone();
    // Session persistence first: the conversation-log path and the resume
    // context both come from the session manager.
    let session_manager = config
        .session_manager
        .take()
        .unwrap_or_else(|| SessionManager::in_memory(&cwd));
    let conversation_log = session_manager
        .get_session_file()
        .map(|path| path.display().to_string())
        .or_else(|| {
            config
                .conversation_log_path
                .as_ref()
                .map(|path| path.display().to_string())
        });
    let settings = crate::settings::SettingsManager::create(&cwd, &config.agent_dir);
    // Resolves the kernel shell before any side effects: an invalid
    // `shellPath` fails session creation with a clear config error.
    let snap = assemble::snapshot_settings(&settings)?;
    let wiring = super::runtime_wiring::wire_session_runtime(
        session_manager,
        &config.agent_dir,
        super::runtime_wiring::RlmWiring {
            model_registry: None,
            subagent_host: config.rlm_subagent_host.clone(),
            usage_store: config.rlm_usage_store.clone(),
            progress_note_emit: config.progress_note_emit.clone(),
            inbox: config.inbox.clone(),
        },
        config.queued_goal_context_purge.clone(),
        config.cron_store.clone(),
    );
    let mcp = assemble::prepare_mcp(&mut config, &settings).await?;
    let resources = load_resources(ResourceLoaderOptions {
        cwd: cwd.clone(),
        agent_dir: config.agent_dir.clone(),
        settings: Some(settings),
        extra_builtin_skill_overrides: mcp.skill_overrides.clone(),
        additional_skill_paths: config.additional_skill_paths.clone(),
        additional_prompt_paths: config.additional_prompt_paths.clone(),
        no_skills: false,
        no_prompt_templates: false,
        no_context_files: false,
        system_prompt: config.custom_system_prompt.clone(),
        append_system_prompt: config.prompt_guidelines.clone(),
        ..Default::default()
    })?;
    let skill_problems: Vec<crate::resources::SkillStatus> = resources
        .skill_statuses
        .iter()
        .filter(|status| status.state.is_problem())
        .cloned()
        .collect();

    let model = config
        .model
        .take()
        .ok_or_else(|| anyhow::anyhow!("a resolved model is required"))?;
    let stream_fn = config
        .stream_fn
        .take()
        .ok_or_else(|| anyhow::anyhow!("a provider stream_fn is required"))?;
    // `model.info` facts, captured before the model moves into the loop.
    let model_info = boot::resolve_model_info(config.model_info.clone(), &model);
    let model_context_window = model.context_window;
    let session_id = wiring.session.lock().await.get_session_id().to_string();

    let mut host = assemble::register_host_handlers(
        &config,
        &wiring,
        &mcp.manager,
        &snap,
        &model_info,
        &session_id,
    )
    .await;
    let kernel =
        assemble::start_kernel(&config, &mut host, &snap, &resources, &mcp, &session_id).await?;
    let session_prompt = assemble::build_prompt(
        &config,
        &resources,
        &kernel,
        &mcp,
        &model_info,
        conversation_log,
        host.session_artifact_dir.as_deref(),
    )
    .await?;
    let system_prompt = session_prompt.effective();

    // Harness digest inputs: global state from the agent dir, local state
    // from the session artifacts (or the daemon-owned conversation log), and
    // the interfaces the digest may reference.
    let group = host.session_artifact_dir.as_deref().and_then(|dir| {
        crate::refinement::group::GroupLookup::for_artifact_dir(&config.agent_dir, dir)
    });
    let digest_context = super::harness_digest::HarnessDigestContext {
        global_dir: crate::refinement::get_global_harness_state_dir(&config.agent_dir),
        local_dir: host.local_harness_dir.clone(),
        group: group.clone(),
        include_ipython: kernel
            .active_tool_names
            .iter()
            .any(|name| name == PYTHON_TOOL_NAME),
        include_shell_examples: kernel.active_tool_names.iter().any(|name| name == "bash"),
        include_refine: kernel.model_visible_skills.iter().any(|skill| {
            !skill.disable_model_invocation
                && skill.name == crate::prompts::system_prompt::REFINE_SKILL_NAME
        }),
    };
    let thinking_level = config.thinking_level.unwrap_or(ThinkingLevel::Off);
    let initial_messages = assemble::restore_history(
        &config,
        &wiring,
        &snap,
        &model,
        thinking_level,
        &skill_problems,
        &kernel.boot_notice_rows,
    )
    .await?;
    let factory_session_model = Some(model.clone());

    let (agent_streams, session_streams) =
        assemble::build_stream_chain(&mut config, &snap, stream_fn, &host.plugins);
    let tool_output_stats = Arc::clone(&session_streams.tool_output_stats);
    let agent = assemble::build_agent(
        &mut config,
        &snap,
        session_id,
        AgentInitialState {
            system_prompt: Some(system_prompt.clone()),
            model: Some(model),
            thinking_level: Some(thinking_level),
            tools: Some(kernel.tools.clone()),
            messages: initial_messages,
        },
        agent_streams,
    );
    let (mut session, telemetry_agent) = assemble::wire_session(assemble::WireInputs {
        config: &config,
        wiring: &wiring,
        resources: &resources,
        snap: &snap,
        host: &host,
        kernel: &kernel,
        agent,
        streams: session_streams,
        session_prompt,
        digest_context,
        model_info,
        model_context_window,
    })
    .await?;

    let telemetry = assemble::install_telemetry(
        &mut config,
        &wiring,
        &host,
        &kernel,
        &mut session,
        &telemetry_agent,
    )
    .await?;
    let goal_driver = wiring.runtime.goal_driver().clone();
    // Each row the session's durable store appends that bills a model call
    // outside the agent loop charges the running goal and telemetry run.
    boot::charge_billed_rows_to(&wiring.rlm_usage.store(), &goal_driver, telemetry.clone()).await;
    // The factory host bridge: registered from `create_session` (the #3184
    // pattern), so the daemon/TUI factory surface resolves against this
    // session's harness dirs, model registry, and the allowlist pin. The
    // kernel owns the runs; the bridge prefights and tunnels. Captured
    // before the loop wiring moves the session model and the digest moves
    // the local harness dir.
    let factory_host =
        super::factory_host::FactoryHost::new(super::factory_host::FactoryHostConfig {
            agent_dir: config.agent_dir.clone(),
            global_harness_dir: crate::refinement::get_global_harness_state_dir(&config.agent_dir),
            local_harness_dir: host.local_harness_dir.clone(),
            group,
            session_model: factory_session_model,
            allowed_models: snap.factory_allowed_models.clone(),
        });
    Ok(SessionEngine {
        session,
        skills: resources.skills,
        skill_diagnostics: resources.skill_diagnostics,
        prompt_templates: resources.prompts,
        agents_files: resources.agents_files,
        system_prompt,
        goal_driver,
        queued_goal_context_purge: config.queued_goal_context_purge.clone(),
        mcp_manager: mcp.manager,
        turn_boundary: host.turn_boundary,
        telemetry,
        rlm_usage: wiring.rlm_usage,
        factory_host,
        rlm_progress_notes: Arc::clone(&wiring.rlm.notes),
        provisioner: kernel.provisioner,
        tool_output_stats,
    })
}

impl SessionEngine {
    /// Cheap snapshot of retained tool output in the model-visible context.
    ///
    /// The accounting is shared with the pressure reminder and rebuilt eagerly
    /// on explicit history replacement, so this never scans transcript text.
    #[must_use]
    pub fn retained_tool_output(&self) -> super::ToolOutputStats {
        *self
            .tool_output_stats
            .read()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
    }

    /// After a model switch, the `model.info` handler and the usage
    /// estimate's context window follow the model the session now runs.
    pub fn update_model_facts(&self, model: &bh_types::ai::Model) {
        super::turn_boundary::TurnBoundaryRequests::rebind_model_facts(
            &self.turn_boundary,
            super::turn_boundary::ModelInfo {
                id: model.id.clone(),
                provider: model.provider.clone(),
                input: model.input.clone(),
            },
            (model.context_window > 0).then_some(model.context_window),
        );
    }

    /// A weak reference for lock-free kernel liveness probes without
    /// joining the strong ownership graph.
    pub fn kernel_provisioner_weak(
        &self,
    ) -> std::sync::Weak<crate::kernel::provisioner::IpythonKernelProvisioner> {
        std::sync::Arc::downgrade(&self.provisioner)
    }

    /// Whether the session's kernel has live background `bash()` work
    /// (TS `isSessionActive`'s `hasBackgroundWork`; the same read the
    /// daemon's liveness probe uses).
    #[must_use]
    pub fn has_background_bash(&self) -> bool {
        self.kernel_provisioner_weak()
            .upgrade()
            .and_then(|provisioner| provisioner.manager())
            .is_some_and(|manager| manager.has_background_work())
    }

    /// Expand a `/skill:<name>` submission into its `<skill>` block for
    /// the accepted-turn row (TS `_expandSkillCommand`; the row the daemon
    /// emits before admission must match the text the model turn
    /// receives). Non-skill inputs pass through unchanged; the admitted
    /// turn's own expansion is idempotent over the block. The
    /// `skill_use_count` counter counts at the admission, not here.
    pub fn expand_skill_submission(&self, text: &str) -> String {
        crate::skills::expand_skill_command(text, &self.skills).0
    }

    /// Record one late (fire-and-forget) `agent_message.send` receipt (TS
    /// `_recordLateIpythonSentAgentMessage`): the receipt persists as a
    /// custom entry and the newest matching `python_repl` tool result
    /// carries it in its `sentAgentMessages` details.
    ///
    /// # Errors
    ///
    /// Returns the persistence failure so the embedding cannot report successful quiescence.
    pub async fn record_late_sent_agent_message(
        &self,
        tool_call_id: &str,
        message: crate::kernel::shared::KernelSentAgentMessage,
    ) -> anyhow::Result<()> {
        super::late_sent_messages::record(
            self.session.session_handle(),
            self.session.agent(),
            tool_call_id,
            &message,
        )
        .await
    }

    /// Withdraw the queued goal-context turns: a minted continuation waiting
    /// in the embedding's queue never runs behind a paused/cleared/replaced goal.
    pub fn purge_queued_goal_contexts(&self) {
        if let Some(purge) = &self.queued_goal_context_purge {
            purge();
        }
    }

    /// Prompt the session (delegates to `AgentSession::prompt`).
    ///
    /// # Errors
    ///
    /// Returns the underlying turn admission error: an invalid prompt, an
    /// already-busy session under its admission rule, or the turn's own failure.
    pub async fn prompt(
        &self,
        text: &str,
        options: PromptOptions,
    ) -> anyhow::Result<PromptOutcome> {
        self.session.prompt(text, options).await
    }

    /// Tear the kernel down now with a final namespace snapshot, for a host that
    /// ends the session but keeps the engine alive; dropping the engine tears the kernel down too.
    /// The session's cached Codex WebSocket closes with it (TS `cleanupSessionResources` on
    /// dispose), so a worker that replaces its session does not hold the old socket until the
    /// idle expiry.
    ///
    /// # Panics
    ///
    /// Panics if the refinement-cancellation mutex is poisoned.
    pub async fn dispose_kernel(&self) {
        self.session
            .refinement_cancel
            .lock()
            .expect("refinement cancellation lock")
            .abort();
        if let Some(session_id) = self.session.agent().session_id() {
            bh_ai::codex_debug::close_websocket_sessions(Some(session_id));
        }
        self.provisioner.dispose(None).await;
    }

    /// One factory activity over this session's live kernel: the `/factory`
    /// view's bridge lane (graph/status/watch/run/stop/resume). A `run`
    /// prefights the spec's declared models first (allowlist pin, request
    /// auth) so a doomed run fails before any child spawns; then the
    /// out-of-band frame carries the request into the kernel's executor,
    /// which owns the run registry.
    ///
    /// # Errors
    ///
    /// Returns an error when the arguments are invalid, the preflight
    /// fails, the session has no running kernel, or the kernel request
    /// fails or does not settle.
    pub async fn factory_activity(
        &self,
        action: &str,
        run_id: Option<&str>,
        spec_id: Option<&str>,
        timeout_ms: Option<u64>,
    ) -> anyhow::Result<serde_json::Value> {
        let request = super::factory_host::FactoryActivityRequest::parse(
            action, run_id, spec_id, timeout_ms,
        )?;
        if request.action == "run" {
            let spec_id = request
                .spec_id
                .as_deref()
                .ok_or_else(|| anyhow::anyhow!("factory activity run requires specId"))?;
            // The preflight reads the harness states, the model catalog,
            // and the auth caches from disk — blocking work off the
            // executor (the daemon's established settings-read posture:
            // `spawn_blocking`, never the async lane), so a stalled
            // filesystem can never stall the worker's other activity.
            let host = self.factory_host.clone();
            let spec_id = spec_id.to_string();
            let preflight = tokio::task::spawn_blocking(move || host.preflight_run(&spec_id))
                .await
                .map_err(|join| anyhow::anyhow!("factory run preflight join failed: {join}"))?;
            preflight?;
        }
        let manager = self
            .provisioner
            .manager()
            .ok_or_else(|| anyhow::anyhow!("Kernel is not running"))?;
        manager
            .factory_activity(
                request.action,
                request.run_id.as_deref(),
                request.spec_id.as_deref(),
                request.timeout_ms,
            )
            .await
    }

    /// Out-of-band kernel bash activity, scoped to this session's live kernel.
    ///
    /// # Errors
    ///
    /// Returns an error when the session has no running kernel, or the
    /// kernel's bash-activity validation or request fails.
    pub async fn bash_activity(
        &self,
        action: &str,
        activity_id: Option<&str>,
        lines: usize,
    ) -> anyhow::Result<serde_json::Value> {
        let manager = self
            .provisioner
            .manager()
            .ok_or_else(|| anyhow::anyhow!("Kernel is not running"))?;
        manager.bash_activity(action, activity_id, lines).await
    }
}

#[cfg(test)]
mod tests;

#[cfg(test)]
mod append_system_tests;

#[cfg(test)]
mod billed_row_tests;
