//! The phases `create_session` runs, in order: settings snapshot, MCP gating,
//! host-handler registration, kernel start, prompt build, history restore,
//! stream-fn chain, agent construction, and session wiring.

use std::path::PathBuf;
use std::sync::Arc;

use bh_agent::agent::{Agent, AgentInitialState, AgentOptions};
use bh_agent::stream::StreamFn;
use bh_agent::types::{Model, ThinkingLevel};
use bh_types::ai::PYTHON_TOOL_NAME;

use super::boot::BootNoticeRows;
use super::SessionEngineConfig;
use crate::kernel::provisioner::IpythonKernelProvisioner;
use crate::kernel::shared::HostRequestHandlers;
use crate::resources::LoadedResources;
use crate::session_engine::runtime_wiring::SessionKernelWiring;
use crate::session_engine::turn_boundary::{ModelInfo, TurnBoundaryRequests};
use crate::settings::{SettingsManager, WebSearchProvider};
use crate::skills::Skill;

/// Settings read once, before `settings` moves into the resource loader.
pub(super) struct SettingsSnapshot {
    kernel_shell_path: Option<PathBuf>,
    kernel_command_prefix: Option<String>,
    pub(super) refinement_settings: SettingsManager,
    service_tier_preference: bh_types::ai::ServiceTier,
    compaction: crate::session_engine::compaction::CompactionSettings,
    compact_agent_callable: bool,
    pub(super) auto_refine_gates: crate::session_engine::refine::AutoRefineGates,
    request_timing: bool,
    pub(super) factory_allowed_models: Option<Vec<String>>,
    python_cell_timeout_ms: u64,
    web_search_provider: WebSearchProvider,
}

pub(super) fn snapshot_settings(settings: &SettingsManager) -> anyhow::Result<SettingsSnapshot> {
    // Resolve the kernel shell once, before any side effects: an invalid
    // `shellPath` must fail session creation with a clear config error
    // naming the setting, not every kernel `bash()` call later.
    let kernel_shell_path = crate::platform::shell::resolve_kernel_bash_shell(
        settings.settings().shell_path.as_deref(),
    )?
    .map(std::path::PathBuf::from);
    // TS injects the prefix only when truthy (an empty string stays unset).
    let kernel_command_prefix = settings
        .settings()
        .shell_command_prefix
        .clone()
        .filter(|prefix| !prefix.is_empty());
    let refinement_settings = settings.reopen();
    let service_tier_preference = settings.get_default_service_tier();
    // Captured before `settings` moves into the resource loader: the
    // compaction budget and the auto-refine gates.
    let compaction_settings = settings.settings().compaction.clone().unwrap_or_default();
    let auto_refine_gates = crate::session_engine::refine::AutoRefineGates::from_settings(
        settings.settings().auto_refine.as_ref(),
    );
    // Request timing: the settings half of the flag is read once here
    // (`settings` moves into the loader); the `BEEHIVE_REQUEST_TIMING` half stays live.
    let request_timing_settings = settings.get_request_timing();
    // Captured before `settings` moves into the resource loader: the
    // factory host bridge's preflight facts (the daemon `allowedModels`
    // pin), like the request-timing snapshot above.
    let factory_allowed_models = settings.get_allowed_models();
    // Captured before `settings` moves into the resource loader: the
    // default cell time limit (default 60s, `0` disables).
    let python_cell_timeout_ms = settings.get_python_cell_timeout_ms();
    let web_search_provider = settings.get_web_search_provider();
    Ok(SettingsSnapshot {
        kernel_shell_path,
        kernel_command_prefix,
        refinement_settings,
        service_tier_preference,
        compaction: crate::session_engine::compaction::CompactionSettings {
            enabled: true,
            reserve_tokens: compaction_settings
                .reserve_tokens
                .unwrap_or(crate::session_engine::compaction::DEFAULT_RESERVE_TOKENS),
            keep_recent_tokens: compaction_settings
                .keep_recent_tokens
                .unwrap_or(crate::session_engine::compaction::DEFAULT_KEEP_RECENT_TOKENS),
        },
        compact_agent_callable: compaction_settings.agent_callable.unwrap_or(true),
        auto_refine_gates,
        request_timing: request_timing_settings,
        factory_allowed_models,
        python_cell_timeout_ms,
        web_search_provider,
    })
}

/// The shared MCP manager plus the generic servers (config's and the gated
/// persistent ones) and the skill overrides the gating produced.
pub(super) struct McpSetup {
    pub(super) manager: Arc<std::sync::Mutex<crate::mcp::McpManager>>,
    pub(super) skill_overrides: Vec<String>,
    pub(super) generic_servers: Vec<String>,
}

pub(super) async fn prepare_mcp(
    config: &mut SessionEngineConfig,
    settings: &SettingsManager,
) -> anyhow::Result<McpSetup> {
    let (mcp_skill_overrides, mcp_generic_servers, built_manager) =
        super::mcp_gating(settings, config.agent_dir.clone()).await?;
    let manager = config
        .mcp_manager
        .take()
        .unwrap_or_else(|| Arc::new(std::sync::Mutex::new(built_manager)));
    let mut skill_overrides = config.extra_builtin_skill_overrides.clone();
    skill_overrides.extend(mcp_skill_overrides);
    let mut generic_servers = config.generic_mcp_servers.clone();
    for server in mcp_generic_servers {
        if !generic_servers.contains(&server) {
            generic_servers.push(server);
        }
    }
    Ok(McpSetup {
        manager,
        skill_overrides,
        generic_servers,
    })
}

/// Host-request handlers and the per-session objects they capture.
pub(super) struct HostSetup {
    pub(super) plugins: Arc<crate::plugins::SessionPlugins>,
    pub(super) handlers: HostRequestHandlers,
    pub(super) session_counters: Arc<crate::session_engine::telemetry::SessionCounters>,
    pub(super) turn_boundary: Arc<TurnBoundaryRequests>,
    pub(super) session_artifact_dir: Option<PathBuf>,
    pub(super) local_harness_dir: Option<PathBuf>,
    pub(super) auto_refine_allowed: bool,
}

pub(super) async fn register_host_handlers(
    config: &SessionEngineConfig,
    wiring: &SessionKernelWiring,
    mcp_manager: &Arc<std::sync::Mutex<crate::mcp::McpManager>>,
    snap: &SettingsSnapshot,
    model_info: &ModelInfo,
    session_id: &str,
) -> HostSetup {
    let plugin_session = crate::plugins::RouteSession {
        active_id: String::new(),
        session_id: session_id.to_string(),
        cwd: config.cwd.display().to_string(),
        name: None,
        depth: config.rlm_depth.unwrap_or(0),
        is_subagent: config.rlm_depth.unwrap_or(0) > 0,
    };
    let plugins = Arc::new(crate::plugins::SessionPlugins::new(
        crate::plugins::PluginHost::new(Some(&config.cwd)),
        plugin_session,
    ));
    let mut handlers = wiring.handlers.clone();
    if let Some(extra) = config.extra_host_handlers.clone() {
        handlers.merge(extra);
    }
    // Per-session counters (MCP connector use, kernel boots, skills, RLM
    // child usage, feature outcomes) ride `agent session ended`; the seams
    // below count into them instead of emitting their own events.
    let session_counters =
        std::sync::Arc::new(crate::session_engine::telemetry::SessionCounters::default());
    // The counters gate from the very creation: the MCP and kernel setup
    // below starts counting (prewarm boots, connector use) long before
    // the first turn installs the session telemetry, so an off switch
    // must already be live — otherwise the pre-install window records
    // what a later enable would send.
    if let Some(telemetry_switch) = config
        .telemetry
        .as_ref()
        .and_then(|telemetry| telemetry.telemetry_enabled.as_ref())
    {
        session_counters.set_telemetry_enabled(telemetry_switch.enabled.clone());
    }
    // The `mcp.*` host requests (config/refresh/begin_login) the kernel's
    // generic MCP registry sends while listing or calling generic servers.
    // Telemetry counts connector use (never the server name) when the
    // session is telemetry-enabled; set before the handlers register so
    // their closures capture the reporter.
    if config.telemetry.is_some() {
        let counters = std::sync::Arc::clone(&session_counters);
        mcp_manager
            .lock()
            .unwrap()
            .set_usage_report(Some(std::sync::Arc::new(move |_action, _server| {
                counters.note_mcp_connector_use();
            })));
    }
    // The kernel's group-scope harness writes report a created entry here
    // (a count rides `agent session ended`; the entry itself never leaves).
    {
        let counters = std::sync::Arc::clone(&session_counters);
        handlers.register(
            "harness.group_entry_created",
            crate::kernel::shared::host_handler(move |_payload| {
                counters.note_group_harness_entries_created(1);
                std::future::ready(Ok(serde_json::json!({})))
            }),
        );
    }
    // The registration takes the shared manager: the inventory handlers
    // serve live views per request.
    crate::mcp::McpManager::register_host_handlers(mcp_manager, &mut handlers);
    let turn_boundary = Arc::new(crate::session_engine::turn_boundary::TurnBoundaryRequests::new());
    let _ = turn_boundary
        .refinement_settings
        .set(snap.refinement_settings.reopen());
    turn_boundary.register_model_info_handler(&mut handlers, model_info.clone());
    if snap.compact_agent_callable {
        turn_boundary.register_compact_handlers(&mut handlers, snap.compaction.keep_recent_tokens);
    }
    // The daemon worker owns persistence outside the session manager, so
    // its conversation-log path implies the same artifact tree.
    let session_artifact_dir: Option<PathBuf> = wiring
        .session
        .lock()
        .await
        .get_session_artifact_dir()
        .or_else(|| {
            config
                .conversation_log_path
                .as_deref()
                .and_then(crate::session_engine::harness_digest::session_artifact_dir_for_log)
        });
    let local_harness_dir =
        crate::refinement::get_local_harness_state_dir(session_artifact_dir.as_deref());
    // The only sessions whose `refine.*` host requests register and the
    // compact-trigger auto-refine may run for.
    let auto_refine_allowed = config.rlm_depth.unwrap_or(0) == 0 && local_harness_dir.is_some();
    if auto_refine_allowed {
        turn_boundary.register_refine_handlers(&mut handlers);
    }
    HostSetup {
        plugins,
        handlers,
        session_counters,
        turn_boundary,
        session_artifact_dir,
        local_harness_dir,
        auto_refine_allowed,
    }
}

/// The booted kernel provisioner and the tool list that exposes it.
pub(super) struct KernelSetup {
    pub(super) provisioner: Arc<IpythonKernelProvisioner>,
    pub(super) tools: Vec<Arc<dyn bh_agent::types::AgentTool>>,
    pub(super) active_tool_names: Vec<String>,
    pub(super) model_visible_skills: Vec<Skill>,
    pub(super) python_skills: Vec<crate::kernel::bootstrap::KernelPythonSkill>,
    pub(super) boot_notice_rows: BootNoticeRows,
    pub(super) bash_notice_agent: super::super::bash_notices::BashNoticeAgentSlot,
}

pub(super) async fn start_kernel(
    config: &SessionEngineConfig,
    host: &mut HostSetup,
    snap: &SettingsSnapshot,
    resources: &LoadedResources,
    mcp: &McpSetup,
    session_id: &str,
) -> anyhow::Result<KernelSetup> {
    let cwd = config.cwd.clone();
    let session_counters = &host.session_counters;
    let session_artifact_dir = &host.session_artifact_dir;
    let handlers = &mut host.handlers;
    // Kernel boots (duration, cold/revived, outcome) count into the
    // session counters.
    let on_bootstrap_result = config.telemetry.as_ref().map(|_| {
        let counters = std::sync::Arc::clone(session_counters);
        std::sync::Arc::new(
            move |stats: crate::kernel::provisioner::KernelBootstrapStats| {
                counters.note_kernel_bootstrap(
                    stats.cold,
                    matches!(
                        stats.outcome,
                        crate::kernel::provisioner::KernelBootstrapOutcome::Ready
                    ),
                    stats.duration_ms,
                );
            },
        ) as crate::kernel::provisioner::KernelBootstrapResultHandler
    });
    // A snapshot in the artifact dir revives the namespace on the next boot
    // of the same session; `has_snapshot` drives the resume prewarm below.
    let has_snapshot = session_artifact_dir
        .as_ref()
        .is_some_and(|dir| crate::kernel::state_snapshot::snapshot_path_in(dir).exists());
    // A boot's `onRestore`/`onUnavailableSkills` can settle before the AgentSession
    // exists, so the rows park in a mailbox it adopts once constructed.
    let boot_notice_rows = std::sync::Arc::new(std::sync::Mutex::new(Vec::<
        bh_types::session::CustomMessage,
    >::new()));
    let on_restore = Some(super::boot::restore_notice_callback(&boot_notice_rows));
    let on_unavailable_skills = Some(super::boot::unavailable_skills_notice_callback(
        &boot_notice_rows,
    ));
    // The daemonless bash-completion lane (TS registers the handlers in
    // every mode): the in-process sinks steer the notice row onto this
    // session's agent and fire the embedding's wake once the agent
    // exists (the slot binds below).
    let bash_notice_agent = crate::session_engine::bash_notices::BashNoticeAgentSlot::default();
    if let Some(wake) = config.bash_notice_wake.clone() {
        crate::session_engine::bash_notices::register_in_process_kernel_notice_handlers(
            &wake,
            &bash_notice_agent,
            handlers,
        );
    }
    // One model-visible skill list, computed now that the host-handler
    // registry is final (every registration, the refine handlers, and
    // the in-process bash notices are in): a controller-backed bundled
    // skill whose host request never registered drops out (TS
    // `_modelVisibleSkills`).
    let model_visible_skills = crate::session_engine::runtime_wiring::model_visible_skills(
        resources.skills.clone(),
        handlers,
    );
    let python_skills =
        crate::session_engine::runtime_wiring::kernel_python_skills(&model_visible_skills);
    // TS resolves the web-search credential on the host: `!command` key refs
    // cannot run in-kernel (the websearch skill's auth.json fallback reads
    // literals and env-var names, not commands). The selected provider's
    // credential is read under the auth lock, then resolved off the async
    // runtime (a `!command` key can block).
    let websearch_env = crate::session_engine::runtime_wiring::resolve_websearch_env(
        &mcp.manager,
        &resources.skills,
        snap.web_search_provider,
    )
    .await?;
    // The cell time limit: daemon-backed sessions arm the settings default
    // (60s, `0` disables); daemonless sessions keep `await bash()`
    // unbounded by design (#3523), so their cells are never interrupted.
    let cell_timeout_ms = crate::session_engine::runtime_wiring::arm_cell_timeout_ms(
        config.daemonless,
        snap.python_cell_timeout_ms,
    );
    let provisioner = crate::session_engine::runtime_wiring::kernel_provisioner(
        session_id.to_string(),
        handlers.clone(),
        python_skills.clone(),
        cwd.clone(),
        &config.agent_dir,
        snap.kernel_shell_path.clone(),
        snap.kernel_command_prefix.clone(),
        websearch_env,
        session_artifact_dir.clone(),
        cell_timeout_ms,
        on_restore,
        config.on_background_work_settled.clone(),
        on_unavailable_skills,
        on_bootstrap_result,
        config.kernel_ready_gate.clone(),
    );
    let mut tools = config.tools.clone();
    if !tools.iter().any(|tool| tool.name() == PYTHON_TOOL_NAME) {
        let definition = crate::tools::ipython::create_ipython_tool_definition(
            &cwd.to_string_lossy(),
            crate::session_engine::runtime_wiring::ipython_tool_options(
                provisioner.clone(),
                config.on_late_sent_agent_message.clone(),
            ),
        );
        tools.push(Arc::new(
            crate::session_engine::tool_bridge::ToolDefinitionBridge::new(definition),
        ));
    }
    let active_tool_names: Vec<String> = tools.iter().map(|tool| tool.name().to_string()).collect();

    // The snapshot arm is not depth-gated: a resumed session prewarms even
    // when the config flag is off, so its namespace revives before the first turn.
    let prewarm_configured =
        config.prewarm_ipython_kernel.unwrap_or(false) && config.rlm_depth.unwrap_or(0) == 0;
    if (prewarm_configured || has_snapshot)
        && active_tool_names
            .iter()
            .any(|name| name == PYTHON_TOOL_NAME)
    {
        provisioner.prewarm();
        super::boot::spawn_mcp_settle(&provisioner, mcp.generic_servers.clone());
    }
    Ok(KernelSetup {
        provisioner,
        tools,
        active_tool_names,
        model_visible_skills,
        python_skills,
        boot_notice_rows,
        bash_notice_agent,
    })
}

pub(super) async fn build_prompt(
    config: &SessionEngineConfig,
    resources: &LoadedResources,
    kernel: &KernelSetup,
    mcp: &McpSetup,
    model_info: &ModelInfo,
    conversation_log: Option<String>,
    session_artifact_dir: Option<&std::path::Path>,
) -> anyhow::Result<crate::prompts::session_prompt::SessionPrompt> {
    let cwd = &config.cwd;
    let active_tool_names = &kernel.active_tool_names;
    let boot_notice_rows = &kernel.boot_notice_rows;
    let model_visible_skills = &kernel.model_visible_skills;
    let prompt_model_selector = format!("{}/{}", model_info.provider, model_info.id);
    let prompt_vision_capable = Some(model_info.input.contains(&bh_types::ai::ModelInput::Image));
    let model_prompts = crate::prompts::model_prompts::load_model_prompts(
        Some(&prompt_model_selector),
        &config.agent_dir,
    );
    if !model_prompts.errors.is_empty() {
        super::boot::push_boot_notice(
            boot_notice_rows,
            crate::prompts::model_prompts::model_prompt_error_message(&model_prompts.errors),
        );
    }
    let prompt_breakdown = crate::prompts::system_prompt::system_prompt_breakdown(
        &crate::prompts::system_prompt::BuildSystemPromptOptions {
            custom_prompt: resources.system_prompt.clone(),
            model_prompt_extras: model_prompts.extras.as_deref(),
            model_prompt_parts: &model_prompts.parts,
            vision_capable: prompt_vision_capable,
            cwd: cwd.display().to_string(),
            messages_path: conversation_log.clone(),
            context_files: resources
                .agents_files
                .iter()
                .map(|file| (file.path.display().to_string(), file.content.clone()))
                .collect(),
            skills: model_visible_skills.clone(),
            selected_tools: Some(
                active_tool_names
                    .iter()
                    .map(String::as_str)
                    .collect::<Vec<_>>(),
            ),
            allow_recursion: config.allow_recursion,
            // A spawned child's prompt must read "depth: N (not root)" with
            // the child-agent reply doctrine, never the root identity.
            rlm_depth: config.rlm_depth,
            factory_child: config.factory_child,
            daemonless: config.daemonless,
            can_spawn: config.rlm_subagent_host.is_some(),
            generic_mcp_servers: mcp.generic_servers.clone(),
            append_system_prompt: Some(resources.append_system_prompt.join("\n\n")),
            ..Default::default()
        },
    );

    crate::prompts::session_prompt::SessionPrompt::open(prompt_breakdown, session_artifact_dir)
        .await
}

/// Rebuild the resumed transcript, report skill problems for a fresh root
/// session, and record the session-start entries.
pub(super) async fn restore_history(
    config: &SessionEngineConfig,
    wiring: &SessionKernelWiring,
    snap: &SettingsSnapshot,
    model: &Model,
    thinking_level: ThinkingLevel,
    skill_problems: &[crate::resources::SkillStatus],
    boot_notice_rows: &BootNoticeRows,
) -> anyhow::Result<Option<Vec<bh_agent::types::AgentMessage>>> {
    let (existing_messages, has_thinking_entry, has_service_tier_entry) = {
        let session = wiring.session.lock().await;
        let messages =
            crate::session_engine::compact_session::rebuilt_context_after_compaction(&session);
        let messages =
            if crate::session_engine::refinement_gate::enabled(Some(&snap.refinement_settings)) {
                messages
            } else {
                crate::session_engine::refinement_gate::without_refinements(messages)
            };
        let has_thinking_entry = session.has_thinking_level();
        let has_service_tier_entry = session.has_service_tier();
        (messages, has_thinking_entry, has_service_tier_entry)
    };
    // Skill problems report once, when a root session starts fresh: a
    // revived session or a child of the same cwd would repeat them.
    if !skill_problems.is_empty()
        && existing_messages.is_empty()
        && config.rlm_depth.unwrap_or(0) == 0
    {
        // No tracing subscriber is installed; the daemon's per-worker log
        // captures stderr.
        for problem in skill_problems {
            eprintln!(
                "Warning: skill {} ({}): {}",
                problem.name,
                problem.path,
                problem.describe()
            );
        }
        super::boot::push_boot_notice(
            boot_notice_rows,
            crate::session_engine::skill_problems_notice::notice_message(skill_problems),
        );
    }
    super::boot::record_session_start_entries(
        &mut *wiring.session.lock().await,
        super::boot::SessionStart {
            resumed: !existing_messages.is_empty(),
            has_thinking_entry,
            has_service_tier_entry,
        },
        model,
        thinking_level,
        snap.service_tier_preference,
    )?;
    // Session entries cross through the shared wire shape (same conversion
    // the compaction rebuild uses).
    Ok(if existing_messages.is_empty() {
        None
    } else {
        Some(
            existing_messages
                .into_iter()
                .filter_map(|message| {
                    let value = serde_json::to_value(&message).ok()?;
                    serde_json::from_value(value).ok()
                })
                .collect(),
        )
    })
}

/// The parts of the stream-fn chain the agent loop consumes.
pub(super) struct AgentStreams {
    stream_fn: StreamFn,
    accounting: crate::session_engine::tool_output_accounting::ToolOutputAccounting,
    request_timing: Arc<crate::session_engine::request_timing::RequestTimingWiring>,
}

/// The parts of the stream-fn chain the session keeps for itself.
pub(super) struct SessionStreams {
    side_question: StreamFn,
    semantic_recorder: Option<Arc<crate::session_engine::semantic_edges::SemanticEdgeRecorder>>,
    pub(super) tool_output_stats: Arc<std::sync::RwLock<crate::session_engine::ToolOutputStats>>,
}

pub(super) fn build_stream_chain(
    config: &mut SessionEngineConfig,
    snap: &SettingsSnapshot,
    stream_fn: StreamFn,
    plugins: &Arc<crate::plugins::SessionPlugins>,
) -> (AgentStreams, SessionStreams) {
    let request_timing_settings = snap.request_timing;
    // One wiring per session owns the flag probe, the JSONL log, and the prompt-build
    // correlation state; the wrappers pass straight through while the flag is off.
    let request_timing_wiring = std::sync::Arc::new(
        crate::session_engine::request_timing::RequestTimingWiring::new(
            std::sync::Arc::new(move || {
                crate::session_engine::request_timing::is_request_timing_enabled(
                    request_timing_settings,
                )
            }),
            crate::session_engine::request_timing::RequestTimingLog::new(&config.agent_dir),
        )
        .with_payload_capture(
            crate::session_engine::request_timing::RequestPayloadCapture::new(&config.agent_dir),
        ),
    );
    // Semantic edges (TS `semantic-edges.ts`): the recorder opens this
    // session's request-id ledger, and its stream wrapper goes OUTERMOST
    // over the timing-instrumented fn (TS `sdk.ts` instruments first, the
    // `AgentSession` constructor wraps semantic edges over it). The side
    // question keeps the pre-semantic fn, so its calls carry no id.
    let timing_stream_fn = crate::session_engine::request_timing::instrument_stream_fn(
        std::sync::Arc::clone(&request_timing_wiring),
        stream_fn,
    );
    let side_question_stream_fn = std::sync::Arc::clone(&timing_stream_fn);
    let semantic_recorder = config.semantic_edges.take().map(|identity| {
        std::sync::Arc::new(
            crate::session_engine::semantic_edges::SemanticEdgeRecorder::open(identity),
        )
    });
    let agent_stream_fn = match &semantic_recorder {
        Some(recorder) => crate::session_engine::semantic_edges::wrap_stream_fn(
            std::sync::Arc::clone(recorder),
            timing_stream_fn,
        ),
        None => timing_stream_fn,
    };
    let tool_output_accounting = crate::session_engine::tool_output_accounting::accounting();
    let tool_output_stats = Arc::clone(&tool_output_accounting.stats);
    let agent_stream_fn = crate::session_engine::model_request_hook::plugin_notes_on_request(
        agent_stream_fn,
        Arc::clone(plugins),
        Arc::clone(&tool_output_stats),
    );
    (
        AgentStreams {
            stream_fn: agent_stream_fn,
            accounting: tool_output_accounting,
            request_timing: request_timing_wiring,
        },
        SessionStreams {
            side_question: side_question_stream_fn,
            semantic_recorder,
            tool_output_stats,
        },
    )
}

pub(super) fn build_agent(
    config: &mut SessionEngineConfig,
    snap: &SettingsSnapshot,
    session_id: String,
    initial_state: AgentInitialState,
    streams: AgentStreams,
) -> Agent {
    let AgentStreams {
        stream_fn,
        accounting,
        request_timing: request_timing_wiring,
    } = streams;
    Agent::new(AgentOptions {
        // Every request in the session carries this identity: providers key prompt caching
        // (`prompt_cache_key`), session headers, and WebSocket/`previous_response_id` reuse on it
        // (TS `sdk.ts` passes `sessionManager.getSessionId()`).
        session_id: Some(session_id),
        initial_state,
        stream_fn: Some(stream_fn),
        tool_result_landing: Some(accounting.landing),
        message_history_changed: Some(accounting.history_changed),
        // The session conversion rules apply at the loop's LLM boundary
        // (TS `convertToLlm`): bookkeeping custom rows drop, everything
        // else (the harness digest included) becomes a user turn.
        convert_to_llm: Some(
            crate::session_engine::request_timing::instrument_convert_to_llm(
                std::sync::Arc::clone(&request_timing_wiring),
                crate::session_engine::refinement_gate::convert_to_llm(
                    snap.refinement_settings.reopen(),
                ),
            ),
        ),
        // The Rust engine wires no transform, so the instrumented seam
        // wraps a pass-through that marks the turn's dispatch moment.
        transform_context: Some(
            crate::session_engine::request_timing::instrument_transform_context(
                std::sync::Arc::clone(&request_timing_wiring),
                crate::session_engine::request_timing::pass_through_transform(),
            ),
        ),
        should_stop_after_turn: Some(super::boot::stop_after_turn_hook(
            config.queued_steering_probe.clone(),
            config.should_stop_after_turn.take(),
        )),
        should_stop_before_turn: config.queued_steering_probe.clone(),
        steering_mode: config.steering_mode,
        follow_up_mode: config.follow_up_mode,
        ..Default::default()
    })
}

/// Everything `wire_session` needs besides the shared setup structs.
pub(super) struct WireInputs<'a> {
    pub(super) config: &'a SessionEngineConfig,
    pub(super) wiring: &'a SessionKernelWiring,
    pub(super) resources: &'a LoadedResources,
    pub(super) snap: &'a SettingsSnapshot,
    pub(super) host: &'a HostSetup,
    pub(super) kernel: &'a KernelSetup,
    pub(super) agent: Agent,
    pub(super) streams: SessionStreams,
    pub(super) session_prompt: crate::prompts::session_prompt::SessionPrompt,
    pub(super) digest_context: crate::session_engine::harness_digest::HarnessDigestContext,
    pub(super) model_info: ModelInfo,
    pub(super) model_context_window: u64,
}

/// Build the `AgentSession` over the agent, apply its setters, and bind the
/// turn-boundary runtime. Also returns the agent for telemetry installation.
pub(super) async fn wire_session(
    inputs: WireInputs<'_>,
) -> anyhow::Result<(super::AgentSession, Arc<Agent>)> {
    let WireInputs {
        config,
        wiring,
        resources,
        snap,
        host,
        kernel,
        agent,
        streams,
        session_prompt,
        digest_context,
        model_info,
        model_context_window,
    } = inputs;
    let refinement_settings = snap.refinement_settings.reopen();
    let turn_boundary = &host.turn_boundary;
    let provisioner = &kernel.provisioner;
    let bash_notice_agent = &kernel.bash_notice_agent;
    let semantic_recorder = streams.semantic_recorder;
    let side_question_stream_fn = streams.side_question;
    let boot_notice_rows = Arc::clone(&kernel.boot_notice_rows);
    let plugins = Arc::clone(&host.plugins);
    let cwd = config.cwd.clone();
    let auto_refine_allowed = host.auto_refine_allowed;
    let auto_refine_gates = snap.auto_refine_gates;
    let agent = Arc::new(agent);
    // The in-process bash-notice sinks bind their agent late: their
    // handlers registered before the agent existed.
    *bash_notice_agent
        .lock()
        .expect("bash notice agent slot lock") = Some(Arc::downgrade(&agent));
    // TS `_startRlmChildRun`'s spawn anchor: the `rlm.spawn` host handler
    // names the parent's in-flight turn through this weak seam (the
    // bridge is built before the agent exists, and a strong edge would
    // cycle the bridge -> agent -> kernel -> bridge graph).
    if let Some(recorder) = &semantic_recorder {
        let _ =
            wiring
                .rlm
                .semantic_spawn
                .set(crate::session_engine::rlm_host::SemanticSpawnAnchor {
                    agent: Arc::downgrade(&agent),
                    recorder: std::sync::Arc::clone(recorder),
                });
    }
    let telemetry_agent = Arc::clone(&agent);
    let mut session = crate::session_engine::AgentSession::from_session_arc(
        agent.clone(),
        wiring.session.clone(),
        resources.prompts.clone(),
        crate::session_engine::refinement_gate::enabled(Some(&refinement_settings))
            .then_some(digest_context.clone()),
    )
    .await?;
    session.prompt_segments = Some(tokio::sync::Mutex::new(session_prompt));
    // Receipts that landed after their cell's tool result persist as
    // custom entries; the build patches them onto the rebuilt tool
    // results (TS `_restoreLateIpythonSentAgentMessages`).
    crate::session_engine::late_sent_messages::restore(&wiring.session, &agent).await;
    // Receipts that record while their cell's row has not landed yet
    // apply as the row lands (TS `_applyLateIpythonSentAgentMessages`):
    // the landing seam runs under the same lock as the state push, so
    // the live row and the persisted one both carry the receipt.
    agent.set_message_end_transform(Some(
        crate::session_engine::late_sent_messages::landing_transform(&wiring.session),
    ));
    session.set_auto_refine(auto_refine_allowed, auto_refine_gates);
    session.set_agent_dir(config.agent_dir.clone());
    session.set_usage_store(wiring.rlm_usage.store());
    // Keep the context descriptor even while disabled, so re-enabling can load it.
    session.harness_digest = Some(digest_context);
    session.refinement_settings = Some(refinement_settings);
    // A disabled startup has never delivered its filtered digest. Defer that
    // first delivery without re-arming digests already consumed in a live session.
    if !session.harness_refinements_enabled() {
        session
            .digest_pending
            .store(true, std::sync::atomic::Ordering::SeqCst);
    }
    // Every compaction path reads the session's resolved compaction
    // settings (TS `getCompactionSettings`): `/compact` matches the
    // `compact.*` turn-boundary tool's `keepRecentTokens`/`reserveTokens`.
    // Every compaction path reads the session's resolved compaction
    // settings (TS `getCompactionSettings`): `/compact` matches the
    // `compact.*` turn-boundary tool's `keepRecentTokens`/`reserveTokens`.
    session.set_compaction_settings(snap.compaction);
    // Summarizer passes resolve their model through the `auxiliaryModel` setting
    // with the session model as fallback, so one-off prompts stay off the prompt-cache prefix.
    session.set_plugins(plugins);
    session.set_auxiliary_model_context(
        crate::session_engine::auxiliary_model::AuxiliaryModelContext {
            cwd,
            agent_dir: config.agent_dir.clone(),
        },
    );
    // The probe holds a WEAK reference: the engine owns the provisioner,
    // and a strong edge here would loop the graph.
    let kernel_state_probe: std::sync::Arc<
        dyn crate::session_engine::ipython_state::CompactionKernelProbe,
    > = std::sync::Arc::new(crate::session_engine::ipython_state::EngineOwnedProbe::new(
        std::sync::Arc::downgrade(provisioner),
    ));
    session.set_kernel_state_probe(Some(kernel_state_probe));
    // The admission path's `/skill:` expansion reads the FULL loader
    // inventory (TS `_expandSkillCommand` expands from the loader); the
    // model-visible list only shapes the prompt, pre-import, and counts.
    session.set_skills(resources.skills.clone());
    session.set_image_model_router(config.image_model_router.clone());
    // The semantic-edge handoff: the daemon's child registry and retry
    // park read the recorder; the side question keeps the pre-semantic
    // fn so its calls carry no id.
    session.set_semantic_edges(semantic_recorder);
    session.set_side_question_stream_fn(side_question_stream_fn);
    // The armed image route never outlives the run that armed it (TS
    // `_clearModelOverrideWhenIdle`: the override drops once the turn is
    // idle, so a picker switch between turns is live immediately — the
    // settle's still-routed guard leaves the switched slot). The settle
    // here is idempotent: an un-armed episode's swap restores the slot
    // it already holds, and the next admission's own settle re-reads
    // fresh state either way.
    if let Some(router) = config.image_model_router.clone() {
        super::boot::reset_image_route_at_agent_end(&agent, router).await;
    }
    // Rows parked by a boot that settled mid-build merge in; later boots
    // push straight into the live session's queue.
    session.adopt_next_turn_rows(boot_notice_rows);

    // `refine.status` answers from the session's own flight counter: the
    // same Arc every refinement run holds its flight guard on.
    turn_boundary.bind_refinements_in_flight(session.refinements_in_flight.clone());
    turn_boundary.bind(crate::session_engine::turn_boundary::TurnBoundaryRuntime {
        agent,
        session: wiring.session.clone(),
        context_window: (model_context_window > 0).then_some(model_context_window),
        model_info,
    });
    Ok((session, telemetry_agent))
}

/// Installs session telemetry (depth-0 sessions only) and hands its handle
/// to the session and the RLM usage producer.
pub(super) async fn install_telemetry(
    config: &mut SessionEngineConfig,
    wiring: &SessionKernelWiring,
    host: &HostSetup,
    kernel: &KernelSetup,
    session: &mut super::super::AgentSession,
    telemetry_agent: &Arc<Agent>,
) -> anyhow::Result<Option<Arc<crate::session_engine::telemetry::SessionTelemetry>>> {
    // Installed only for depth-0 sessions: subagents never double-report.
    let telemetry = match (config.telemetry.take(), config.rlm_depth.unwrap_or(0)) {
        (Some(wiring), 0) => {
            let skill_counts = crate::session_engine::telemetry::SkillCounts {
                skill_count: kernel.model_visible_skills.len(),
                python_skill_count: kernel.python_skills.len(),
            };
            let installed = crate::session_engine::telemetry::install_session_telemetry(
                telemetry_agent,
                &wiring,
                Some(skill_counts),
                Arc::clone(&host.session_counters),
            )
            .await?;
            Some(Arc::new(installed))
        }
        _ => None,
    };

    // The `skill_use_count` session counter counts through the session's
    // telemetry handle (installed once the telemetry composition decided
    // whether this session reports at all).
    if let Some(telemetry) = telemetry.as_ref() {
        session.set_skill_telemetry(telemetry.clone());
        // Same lifetime for the `rlm_child_*` session counters: the
        // producer's flush counts through this handle.
        wiring.rlm_usage.set_telemetry(telemetry.clone());
    }
    Ok(telemetry)
}
