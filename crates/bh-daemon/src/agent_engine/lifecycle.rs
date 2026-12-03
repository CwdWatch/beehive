//! The engine's lifecycle surface: the constructor and the session
//! build/adopt/retire cycle, the closed-state markers, the skill
//! expansion and session-command funnels, and the kernel host wiring.
use std::sync::atomic::Ordering;

use super::{
    execute_session_command, json_round_trip, map_thinking_level,
    register_agent_message_host_handlers, register_agent_observe_host_handlers,
    switchable_stream_fn_with_live_auth, AgentEngineConfig, AgentSessionEngine, Arc,
    CoreSessionEngine, EngineModelSelection, FeatureNote, HostRequestHandlers,
    LinkAgentMessageController, LinkAgentObserveController, Model, OverflowRecovery,
    ProducerUsageSink, PromptContextBoundary, ProviderTarget, QuotaParkState,
    SessionCommandExecution, SessionCommandParams, SessionEngineConfig, SupervisorChildSessions,
    Value,
};

/// The instruction the floor appends to a bare skill invocation: ask what
/// the user wants first, never an imperative to execute.
pub(crate) const BARE_SKILL_INVOCATION_INSTRUCTION: &str = "The user invoked this skill with no task text - ask what they want before executing any protocol inside it.";

impl AgentSessionEngine {
    /// Build the engine: the shared async runtime, the model selection
    /// (create config), the supervisor link, the children registry, and the
    /// MCP store.
    ///
    /// # Errors
    ///
    /// Returns an error when the multi-thread runtime cannot be built.
    ///
    /// # Panics
    ///
    /// The MCP closures here panic on a poisoned engine cwd lock.
    pub fn new(config: AgentEngineConfig) -> anyhow::Result<Self> {
        let runtime = crate::async_safe_runtime::AsyncSafeRuntime::new_multi_thread()?;
        let session_file = std::sync::Mutex::new(config.session_file.clone());
        let selection = EngineModelSelection {
            provider: config.provider.clone(),
            model: config.model.clone(),
            api_key: config.api_key.clone(),
            thinking: config.thinking,
        };
        let link = Arc::new(crate::supervisor_link::SupervisorLink::new(
            config
                .supervisor_link
                .as_ref()
                .map_or_default(|link_config| link_config.socket_path.clone()),
        ));
        let model_refusal_telemetry =
            std::sync::Arc::new(crate::model_allowlist::ModelRefusalTelemetry::new(
                config.agent_dir.clone(),
                config.telemetry_disabled == Some(true),
            ));
        let children = config.supervisor_link.as_ref().map(|link_config| {
            Arc::new(SupervisorChildSessions::new(
                Arc::clone(&link),
                config.agent_dir.clone(),
                link_config.active_session_id.clone(),
                std::sync::Arc::clone(&model_refusal_telemetry),
                link_config.worker_token.clone(),
            ))
        });
        let autonomous_driver = std::sync::RwLock::new(std::sync::Arc::new(
            bh_core::autonomous::ShellAutonomousDriver::new(config.cwd.clone()),
        )
            as std::sync::Arc<dyn bh_core::autonomous::AutonomousDriver>);
        bh_core::plugins::register_project_dir(&config.cwd);
        let cwd = std::sync::Arc::new(std::sync::RwLock::new(config.cwd.clone()));
        // The ACP MCP store (auth storage construction is blocking, off the hot async paths).
        let agent_dir = config.agent_dir.clone();
        // Executable MCP settings and catalog sources are user/global only.
        // Re-read per resolve so refresh sees user changes without project overrides.
        let mcp_cwd = std::sync::Arc::clone(&cwd);
        let mcp_agent_dir = agent_dir.clone();
        let catalog_cwd = std::sync::Arc::clone(&cwd);
        let catalog_agent_dir = agent_dir.clone();
        let user_servers: bh_core::mcp::UserServersFn = std::sync::Arc::new(move || {
            // The live cwd slot, not the construction-time cwd: the rebind must reach the MCP
            // settings discovery.
            let mcp_cwd = mcp_cwd.read().expect("engine cwd lock").clone();
            let settings = bh_core::settings::SettingsManager::create(&mcp_cwd, &mcp_agent_dir);
            Some(
                settings
                    .global_settings()
                    .mcp_servers
                    .clone()
                    .unwrap_or_default()
                    .into_iter()
                    .filter_map(|(server, server_config)| {
                        serde_json::from_value(server_config)
                            .ok()
                            .map(|parsed| (server, parsed))
                    })
                    .collect::<std::collections::HashMap<String, bh_core::mcp::McpServerConfig>>(),
            )
        });
        let oauth_user_servers = std::sync::Arc::clone(&user_servers);
        let mcp = bh_core::mcp::McpManager::new(bh_core::mcp::McpManagerOptions {
            auth_storage: bh_core::auth::AuthStorage::create_with_oauth(
                &agent_dir,
                std::sync::Arc::new(bh_core::mcp::McpOAuth::new(oauth_user_servers)),
            ),
            get_user_servers: Box::new(move || user_servers()),
            begin_login: None,
            agent_dir: Some(agent_dir),
            get_catalog_sources: Some(Box::new(move || {
                // Declared local service-catalog sources, re-read per resolve.
                let catalog_cwd = catalog_cwd.read().expect("engine cwd lock").clone();
                let settings =
                    bh_core::settings::SettingsManager::create(&catalog_cwd, &catalog_agent_dir);
                settings
                    .global_settings()
                    .mcp_catalog_sources
                    .clone()
                    .unwrap_or_default()
            })),
            remote_source: None,
            probe_override: None,
        });
        // The kernel's `mcp.begin_login` host request: the worker runs the
        // OAuth login; wired before any session registers host handlers.
        let mcp = std::sync::Arc::new(std::sync::Mutex::new(mcp));
        crate::mcp_login::wire_worker_mcp_login(
            &mcp,
            std::sync::Arc::new(crate::mcp_login::WorkerMcpLoginUi::from_env()),
            std::sync::Arc::new(bh_core::mcp::ReqwestOAuthHttp::new()),
        );
        // Queue delivery modes arrive at create, so the engine starts
        // unseeded (None keeps the TS default "one-at-a-time").
        let queue_modes = std::sync::Mutex::new((None, None));
        Ok(Self {
            runtime,
            config,
            mcp,
            refinement_completion_sink: std::sync::Mutex::new(None),
            late_agent_message_sink: std::sync::Mutex::new(None),
            goal_budget_crossed: std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false)),
            goal_input_probe: std::sync::Mutex::new(None),
            goal_admission_sink: std::sync::Mutex::new(None),
            kernel_notice_sink: std::sync::Mutex::new(None),
            bash_consumed_sink: std::sync::Mutex::new(None),
            inbox: std::sync::Mutex::new(None),
            inbox_read_hook: std::sync::Mutex::new(None),
            goal_queue_purge: std::sync::Mutex::new(None),
            goal_backoff_wake_job_id: std::sync::Mutex::new(None),
            stale_goal_terminal_pending: std::sync::Mutex::new(None),
            queue_modes,
            registered_jobs_probe: std::sync::Mutex::new(None),
            session_file,
            selection: std::sync::RwLock::new(selection.clone()),
            restored_model: std::sync::Mutex::new(None),
            startup_scope: std::sync::Mutex::new(None),
            initial_selection: std::sync::RwLock::new(selection),
            effective_thinking: std::sync::RwLock::new(None),
            service_tier: std::sync::RwLock::new(None),
            session: std::sync::Arc::new(tokio::sync::Mutex::new(None)),
            core_state: std::sync::Mutex::new(super::core_state::CoreSessionState::Unbuilt),
            threshold_yielded: std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false)),
            threshold_checks_enabled: std::sync::Arc::new(std::sync::atomic::AtomicBool::new(
                false,
            )),
            session_build: tokio::sync::Mutex::new(()),
            pending_branch: std::sync::Mutex::new(None),
            prompt_context_boundary: std::sync::Mutex::new(None),
            provider_target: std::sync::Arc::new(std::sync::RwLock::new(None)),
            request_auth_oauth: std::sync::Arc::new(bh_core::auth::ProviderOAuth::new()),
            request_auth_registry: std::sync::Mutex::new(None),
            image_route: std::sync::Mutex::new(None),
            plugin_host: std::sync::OnceLock::new(),
            auto_compaction_toggle: std::sync::atomic::AtomicBool::new(true),
            plugin_last_target: std::sync::Mutex::new(None),
            reload_lock: std::sync::Mutex::new(()),
            own_summary: std::sync::Arc::new(std::sync::Mutex::new(None)),
            create_resources: std::sync::RwLock::default(),
            autonomous: std::sync::Arc::new(tokio::sync::Mutex::new(
                bh_core::autonomous::create_autonomous_runtime_state(None, None),
            )),
            link,
            children,
            usage_producer: std::sync::Mutex::new(None),
            rlm_usage_store: std::sync::Mutex::new(None),
            quota_park: std::sync::Arc::new(std::sync::Mutex::new(None)),
            quota_parked_this_run: std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false)),
            turn_seats: std::sync::Arc::new(std::sync::atomic::AtomicUsize::new(0)),
            parked_drains: std::sync::Arc::new(std::sync::atomic::AtomicUsize::new(0)),
            autonomous_driver,
            autonomous_driver_default: std::sync::atomic::AtomicBool::new(true),
            held_autonomous_continuation: std::sync::Mutex::new(None),
            autonomous_admission: std::sync::Mutex::new(None),
            autonomous_awaits_rlm_work: std::sync::atomic::AtomicBool::new(false),
            self_weak: std::sync::Mutex::new(None),
            autonomous_queue_purge: std::sync::Mutex::new(None),
            cwd,
            rlm_depth: std::sync::atomic::AtomicU32::new(0),
            factory_child: std::sync::atomic::AtomicBool::new(false),
            rlm_max_depth_source: std::sync::Mutex::new("default"),
            pending_max_depth: std::sync::Mutex::new(None),
            reloaded_goal_update: std::sync::Mutex::new(None),
            faux_model: std::sync::OnceLock::new(),
            overflow_recovery: std::sync::Mutex::new(OverflowRecovery::default()),
            auto_compaction_abort: std::sync::Mutex::new(None),
            compaction_summary_sink: std::sync::Mutex::new(None),
            progress_note_emit: std::sync::Mutex::new(None),
            model_refusal_telemetry,
            semantic_identity: std::sync::Mutex::new(None),
        })
    }

    /// Replace the autonomous continuation policy. Call before the first admitted turn.
    ///
    /// # Panics
    ///
    /// Panics when the autonomous-driver lock is poisoned.
    pub fn set_autonomous_driver(
        &self,
        driver: std::sync::Arc<dyn bh_core::autonomous::AutonomousDriver>,
    ) {
        self.autonomous_driver_default
            .store(false, std::sync::atomic::Ordering::Relaxed);
        *self
            .autonomous_driver
            .write()
            .expect("autonomous driver lock") = driver;
    }

    pub(crate) fn cwd(&self) -> std::path::PathBuf {
        self.cwd.read().expect("engine cwd lock").clone()
    }

    /// Expand a `/skill:<name>` submission against the core session
    /// (built here when needed); non-skill inputs and build failures
    /// pass through unchanged.
    pub(crate) fn expand_skill_submission(&self, text: &str) -> String {
        // The floor keys on the ORIGINAL invocation's shape, not the
        // expanded parse: a skill body can contain a close tag plus a
        // `\n\n` tail that parses as a trailing user message.
        let bare_invocation = bh_types::slash_commands::parse_slash_command(text)
            .is_some_and(|(name, args)| name.starts_with("skill:") && args.trim().is_empty());
        let Ok(model) = self.resolve_model() else {
            return text.to_string();
        };
        if let Err(error) = self.ensure_core_session(&model) {
            eprintln!("skill submission expansion skipped: session build failed: {error:#}");
            return text.to_string();
        }
        let expanded = self.runtime.block_on(async {
            let guard = self.session.lock().await;
            match guard.as_deref() {
                Some(engine) => engine.expand_skill_submission(text),
                None => text.to_string(),
            }
        });
        if bare_invocation && bh_types::skill_blocks::parse_skill_block(&expanded).is_some() {
            return format!("{expanded}\n\n{BARE_SKILL_INVOCATION_INSTRUCTION}");
        }
        expanded
    }

    /// The async build of the core session, awaited on the caller's
    /// runtime: unbuilt read seams build here.
    pub(crate) async fn ensure_core_session_async(&self, model: &Model) -> anyhow::Result<()> {
        let _build = self.session_build.lock().await;
        {
            let guard = self.session.lock().await;
            if guard.is_some() {
                return Ok(());
            }
        }
        let built = Arc::new(self.build_session(model).await?);
        if let Err(error) = self.adopt_built_session(&built).await {
            self.retire_handles();
            return Err(error);
        }
        self.session.lock().await.replace(built);
        Ok(())
    }

    /// Install the worker's live compaction summary-delta sink: every built session adopts it.
    ///
    /// # Panics
    ///
    /// Panics when the sink slot's mutex is poisoned.
    pub fn set_compaction_summary_sink(
        &self,
        sink: bh_core::session_engine::compaction_exec::SummaryDeltaSink,
    ) {
        *self
            .compaction_summary_sink
            .lock()
            .expect("compaction summary sink lock") = Some(sink);
    }

    pub(crate) fn set_rlm_usage_store(
        &self,
        store: std::sync::Arc<dyn bh_core::session_engine::rlm_usage::RlmChildUsageStore>,
    ) {
        *self.rlm_usage_store.lock().expect("rlm usage store lock") = Some(store);
    }

    /// Installs the worker's accepted-note announcer, threaded into every
    /// session build.
    ///
    /// # Panics
    ///
    /// Panics when the announcer slot's mutex is poisoned.
    pub fn set_progress_note_emit(
        &self,
        emit: bh_core::session_engine::rlm_host::RlmProgressNoteEmit,
    ) {
        *self
            .progress_note_emit
            .lock()
            .expect("progress note emit lock") = Some(emit);
    }

    /// Persist a provider failure discovered while rebuilding an active goal,
    /// then arm the same delayed continuation used for live failed turns.
    pub(crate) async fn flush_pending_stale_goal_terminal(&self) {
        let pending = self
            .stale_goal_terminal_pending
            .lock()
            .expect("stale terminal pending lock")
            .take();
        let Some(pending) = pending else {
            return;
        };
        let Some(handles) = self.built_handles() else {
            return;
        };
        let mut driver = handles.goal.driver.lock().await;
        let mut session = handles.goal.session.lock().await;
        let recorded = driver.record_failed_turn(&mut session, pending.last_error.as_deref(), None);
        let wake_at = driver.backoff_wake_at();
        drop(session);
        drop(driver);
        if let Err(persist_error) = recorded {
            eprintln!("bh-daemon: stale goal failure persist failed: {persist_error:#}");
            return;
        }
        if let Some(wake_at) = wake_at {
            if self.schedule_goal_backoff_wake(wake_at).await.is_none() {
                eprintln!("bh-daemon: could not schedule the recovered goal's wake");
            }
        }
    }

    async fn adopt_built_session(&self, built: &Arc<CoreSessionEngine>) -> anyhow::Result<()> {
        self.adopt_handles(Arc::new(super::core_state::BuiltHandles::of(built).await));
        if let Some(sink) = self
            .compaction_summary_sink
            .lock()
            .expect("compaction summary sink lock")
            .clone()
        {
            built.session.set_compaction_summary_sink(sink);
        }
        built
            .session
            .set_auto_compaction_enabled(self.auto_compaction_toggle.load(Ordering::Relaxed));
        // The in-run autonomous continuation hook (the goal seam keeps its own boundary mint).
        self.install_autonomous_continuation_hook_on(built.session.agent());
        self.adopt_usage_producer(built).await;
        if let Some(handles) = self.built_handles() {
            let mut manager = handles.goal.session.lock().await;
            self.flush_pending_max_depth(&mut manager);
        }
        let mut durable = self.load_durable_session().await?;
        // The worker persisted accepted rows while this lazy session built.
        // Keep its whole durable window, but seed the loop only through the
        // stable pre-admission leaf. Content/timestamps are never deduplicated.
        let prompt_context_boundary = self
            .prompt_context_boundary
            .lock()
            .expect("prompt context boundary lock")
            .clone();
        let entries = durable
            .pending_branch
            .as_deref()
            .or_else(|| {
                durable
                    .window
                    .as_ref()
                    .map(bh_core::session::window::WindowedSessionStore::entries)
            })
            .or(durable.branch.as_deref());
        let (prompt_context, admitted_user_ids) =
            replay_prompt_context(prompt_context_boundary.as_ref(), entries)?;
        if let Some(state) = durable.seed.take() {
            self.restore_goal_seed(state, &durable).await;
        }
        let DurableSession {
            pending_branch,
            window: shared_window,
            branch: mut shared_branch,
            ..
        } = durable;
        if let Some(entries) = pending_branch {
            built.session.rebuild_branch_context(entries).await?;
            built
                .session
                .shared_persistence()
                .lock()
                .await
                .replay_admitted_user_rows(admitted_user_ids)?;
            if let Some(messages) = prompt_context {
                built
                    .session
                    .agent()
                    .set_messages(messages.iter().filter_map(json_round_trip).collect())
                    .await;
            }
            // A moved branch restores its own park (the early return would leave the previous
            // branch's park armed).
            self.restore_quota_park(built).await;
            self.flush_pending_stale_goal_terminal().await;
            self.finish_prompt_context_adoption(prompt_context_boundary.as_ref());
            return Ok(());
        }
        // Restore the retained context and certified metadata without loading discarded bodies.
        if let Some(window) = shared_window {
            built.session.restore_windowed_context(window).await;
            // This worker holds the runtime lease: exactly one writer per
            // lease certifies the window cache; the release flushes the
            // snapshot.
            built
                .session
                .shared_persistence()
                .lock()
                .await
                .set_append_ownership(bh_core::session::window::AppendOwnership::SessionLeaseHeld);
            self.flush_pending_stale_goal_terminal().await;
        } else if let Some(entries) = shared_branch.take().filter(|entries| !entries.is_empty()) {
            built.session.rebuild_branch_context(entries).await?;
            self.flush_pending_stale_goal_terminal().await;
        }
        built
            .session
            .shared_persistence()
            .lock()
            .await
            .replay_admitted_user_rows(admitted_user_ids)?;
        if let Some(messages) = prompt_context {
            built
                .session
                .agent()
                .set_messages(messages.iter().filter_map(json_round_trip).collect())
                .await;
        }
        self.restore_quota_park(built).await;
        // The walk and replay allocated transient trees several times the
        // retained size: release the freed heap.
        bh_types::memory_release::trim_freed_heap();
        self.finish_prompt_context_adoption(prompt_context_boundary.as_ref());
        Ok(())
    }

    /// Hands the retired usage producer's registrations to the new build and
    /// re-points the live children at it.
    async fn adopt_usage_producer(&self, built: &Arc<CoreSessionEngine>) {
        // Live children outlive the rebuild and registered their spawns on the old producer:
        // adopt those registrations before the new sink observes, or the first post-swap
        // report drops against a producer that never saw the spawn.
        if let Some(children) = &self.children {
            let retired = self
                .usage_producer
                .lock()
                .expect("usage producer lock")
                .take();
            if let Some(retired) = retired {
                built.rlm_usage.adopt_registrations(&retired).await;
            }
            children.set_usage_sink(std::sync::Arc::new(ProducerUsageSink(
                std::sync::Arc::clone(&built.rlm_usage),
            )));
            *self.usage_producer.lock().expect("usage producer lock") =
                Some(std::sync::Arc::clone(&built.rlm_usage));
            // The semantic-edge handoff (the same per-build pattern): the
            // settle watcher records a returned child's last committed
            // request into this recorder.
            children.set_semantic_edges(built.session.semantic_edges());
        }
    }

    /// The pending moved branch, the persisted goal seed, and the retained
    /// window or branch entries, read from the durable store.
    async fn load_durable_session(&self) -> anyhow::Result<DurableSession> {
        let pending_branch = self
            .pending_branch
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .take();
        // Rehydrate the goal driver from the durable store (a moved
        // branch's latest entry wins), seeding the published baseline so
        // it never announces itself.
        let seed;
        let mut shared_window = None;
        let mut shared_branch = None;
        {
            let path = self
                .session_file
                .lock()
                .unwrap_or_else(std::sync::PoisonError::into_inner)
                .clone();
            if let Some(entries) = &pending_branch {
                seed = crate::goal_state_persist::goal_state_in_branch(entries);
            } else {
                let (goal, window, branch) = tokio::task::spawn_blocking(move || {
                    // Window present -> snapshot goal + adopt; the full reader's branch entries
                    // otherwise.
                    let Some(path) = path else {
                        return (None, None, None);
                    };
                    if let Ok(Some(window)) =
                        bh_core::session::window::WindowedSessionStore::open(&path)
                    {
                        let goal = window.goal_state().cloned();
                        (goal, Some(window), None)
                    } else {
                        let store = crate::session_store::SessionFile::open(&path).ok();
                        let goal = store
                            .as_ref()
                            .and_then(crate::goal_state_persist::goal_state_in_session_file);
                        let branch = store.map(|store| store.branch_file_entries());
                        (goal, None, branch)
                    }
                })
                .await?;
                seed = goal;
                shared_window = window;
                shared_branch = branch;
            }
        }
        Ok(DurableSession {
            pending_branch,
            seed,
            window: shared_window,
            branch: shared_branch,
        })
    }

    /// Rehydrates the goal driver from the persisted goal; a trailing provider
    /// failure on an active goal is staged for the post-adoption flush.
    async fn restore_goal_seed(&self, state: bh_core::goals::GoalState, durable: &DurableSession) {
        // Preserve a trailing provider failure as diagnostics on the
        // active goal and persist it after context adoption.
        let mut stale_error = None;
        if state.status == bh_core::goals::GoalStatus::Active {
            let scan: Option<Vec<bh_types::session::FileEntry>> = durable
                .pending_branch
                .clone()
                .or_else(|| durable.branch.clone())
                .or_else(|| {
                    durable
                        .window
                        .as_ref()
                        .map(|window| window.entries().to_vec())
                });
            if let Some(entries) = scan {
                if let Some(error) = bh_core::goals::stale_active_goal_failure(&entries) {
                    stale_error = Some(error);
                }
            }
        }
        if let Some(error) = stale_error {
            // Context adoption would replace an immediate write, so stage
            // the active diagnostic state for the post-adoption flush.
            let failed_turn = bh_core::goals::normalize_goal_state(bh_core::goals::GoalState {
                last_reason: Some(error.clone()),
                last_error: Some(error),
                ..state.clone()
            });
            if let Some(handles) = self.built_handles() {
                let mut driver = handles.goal.driver.lock().await;
                driver.restore_from_persisted(failed_turn.clone());
                drop(driver);
                *handles.published_goal.lock().expect("published goal lock") = Some(state);
            }
            *self
                .stale_goal_terminal_pending
                .lock()
                .expect("stale terminal pending lock") = Some(failed_turn);
        } else if let Some(handles) = self.built_handles() {
            let mut driver = handles.goal.driver.lock().await;
            driver.restore_from_persisted(state.clone());
            drop(driver);
            *handles.published_goal.lock().expect("published goal lock") = Some(state);
        }
    }

    /// Clear only the boundary this completed adoption observed. A failed
    /// build keeps it for the demand retry, and a newer captured leaf survives.
    fn finish_prompt_context_adoption(&self, adopted: Option<&PromptContextBoundary>) {
        let mut current = self
            .prompt_context_boundary
            .lock()
            .expect("prompt context boundary lock");
        if current.as_ref() == adopted {
            *current = None;
        }
    }

    /// Scan the branch entries for the park this branch ended on and re-arm the live park state.
    /// A previous build's park is cleared first, so it never survives onto a
    /// branch that did not park.
    async fn restore_quota_park(&self, built: &CoreSessionEngine) {
        *self
            .quota_park
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner) = None;
        let persistence = built.session.shared_persistence();
        let manager = persistence.lock().await;
        let Some(persisted) = manager.latest_quota_park() else {
            return;
        };
        drop(manager);
        let now_ms = crate::util::now_ms();
        if persisted.resume_at_ms <= now_ms {
            // The wake time passed: the durable wake job owns the resume.
            return;
        }
        // A missing wake job is rebuilt and recorded for the next restart;
        // a user-cancelled one is honored by leaving the session unparked.
        let job_id = match &persisted.job_id {
            Some(job_id) if self.quota_wake_job_active(job_id) => persisted.job_id.clone(),
            Some(job_id)
                if self.cron_wiring().is_some_and(|wiring| {
                    wiring.store.list().iter().any(|job| &job.id == job_id)
                }) =>
            {
                return;
            }
            Some(_) | None => self.create_quota_resume_job(persisted.resume_at_ms).await,
        };
        if job_id != persisted.job_id {
            // Write through the BUILT session (the installed slot is
            // still empty). A failed write only logs.
            if let Err(write_error) = self
                .append_quota_park_entry(
                    Some(built.session.shared_persistence()),
                    persisted.resume_at_ms,
                    persisted.park_count,
                    job_id.as_deref(),
                    None,
                )
                .await
            {
                eprintln!("bh-daemon: restored quota park entry write failed: {write_error}");
            }
        }
        *self
            .quota_park
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner) = Some(QuotaParkState {
            park_count: persisted.park_count,
            resume_at_ms: persisted.resume_at_ms,
            job_id,
            wake_retries: 0,
        });
    }

    /// Retire the live runtime so the next demand seam rebuilds a fresh
    /// session against the moved file. The kernel disposes first — it
    /// must not carry the old session's namespace — and the build gate
    /// is held across the teardown.
    pub(crate) async fn retire_session_runtime(&self) {
        let _build = self.session_build.lock().await;
        let built = self.session.lock().await.take();
        self.retire_handles();
        *self
            .prompt_context_boundary
            .lock()
            .expect("prompt context boundary lock") = None;
        *self
            .quota_park
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner) = None;
        // The retired session's inbox goes with it: a replacement's
        // build installs the next session's store, so a retired store
        // can never serve reads or take appends across the swap.
        self.clear_inbox();
        // The retired session's provider target goes with it: a pre-build demand seam resolves the
        // CURRENT model.
        *self.provider_target.write().expect("provider target lock") = None;
        if let Some(engine) = built {
            // The teardown drops the compact-trigger state with a version bump: an in-flight
            // review round never applies its edits.
            engine.session.discard_compact_auto_refine();
            if let Some(telemetry) = &engine.telemetry {
                let _ = telemetry.end().await;
            }
            engine.dispose_kernel().await;
        }
    }

    /// Tear the built session's kernel down. The engine object survives
    /// the call (the worker process outlives its session): the explicit
    /// seam the worker invokes at every session end — the kernel never
    /// outlives the session that owns it.
    pub async fn dispose_kernel(&self) {
        let guard = self.session.lock().await;
        if let Some(engine) = guard.as_deref() {
            engine.dispose_kernel().await;
        }
    }

    /// Session-scoped kernel shell activity; never builds a new session/kernel.
    ///
    /// # Errors
    ///
    /// Returns an error when no session kernel is running or its own
    /// shell-activity call fails.
    pub async fn bash_activity(
        &self,
        action: &str,
        activity_id: Option<&str>,
        lines: usize,
    ) -> anyhow::Result<Value> {
        let engine = self
            .session
            .lock()
            .await
            .clone()
            .ok_or_else(|| anyhow::anyhow!("Kernel is not running"))?;
        engine.bash_activity(action, activity_id, lines).await
    }

    /// One factory activity over this session's kernel (the `/factory`
    /// view's lane); never builds a new session/kernel.
    ///
    /// # Errors
    ///
    /// Returns an error when no session kernel is running ("Kernel is
    /// not running"), the preflight fails, or the kernel's own factory
    /// activity call fails.
    pub async fn factory_activity(
        &self,
        action: &str,
        run_id: Option<&str>,
        spec_id: Option<&str>,
        timeout_ms: Option<u64>,
    ) -> anyhow::Result<Value> {
        let engine = self
            .session
            .lock()
            .await
            .clone()
            .ok_or_else(|| anyhow::anyhow!(bh_types::daemon::KERNEL_NOT_RUNNING_MESSAGE))?;
        engine
            .factory_activity(action, run_id, spec_id, timeout_ms)
            .await
    }

    /// Build the core session once (same once-only rule as `session_agent`),
    /// through the same guarded funnel.
    pub(crate) fn ensure_core_session(&self, model: &Model) -> anyhow::Result<()> {
        self.runtime
            .block_on(async { self.ensure_core_session_async(model).await })
    }

    /// Execute one session slash command against the built session:
    /// resolve the model, build on first use, then run the bh-core
    /// executor.
    pub(crate) fn execute_session_command(
        &self,
        command: &bh_core::session_engine::slash_commands::SessionSlashCommand,
        images: &[bh_agent::types::ImageContent],
    ) -> anyhow::Result<SessionCommandExecution> {
        let model = self.session_model()?;
        self.ensure_core_session(&model)?;
        let (model, api_key) = self.resolve_request_target(model);
        let mut autonomous = self.autonomous.blocking_lock();
        let mut params = SessionCommandParams {
            model: &model,
            api_key,
            autonomous: &mut autonomous,
        };
        // The lock covers the clone only: the command below can run a summarizer call, so the
        // mutex must not ride it.
        let core = self
            .session
            .blocking_lock()
            .clone()
            .expect("session built by ensure_core_session");
        Ok(self
            .runtime
            .block_on(async { execute_session_command(&core, &mut params, command, images).await }))
    }

    /// The current explicit selection (create-config flags over the
    /// process fallback). `pub(crate)`: the image-route probe reads the
    /// create-config key pin.
    pub(crate) fn current_selection(&self) -> EngineModelSelection {
        self.selection.read().expect("model selection lock").clone()
    }

    /// Kernel host-request handlers for messaging and observation,
    /// routed through the supervisor link. `None` outside a daemon worker.
    fn extra_host_handlers(&self) -> Option<HostRequestHandlers> {
        let config = self.config.supervisor_link.as_ref()?;
        let sender = Arc::new(LinkAgentMessageController::new(
            Arc::clone(&self.link),
            config.active_session_id.clone(),
            config.worker_token.clone(),
            Arc::clone(&self.own_summary),
            self.children.clone(),
        ));
        let session = Arc::clone(&self.session);
        let feature_note: FeatureNote = Arc::new(move |feature, outcome| {
            let session = Arc::clone(&session);
            tokio::spawn(async move {
                let guard = session.lock().await;
                if let Some(telemetry) = guard
                    .as_deref()
                    .and_then(|engine| engine.telemetry.as_ref())
                {
                    telemetry.note_feature_outcome(feature, outcome, None);
                }
            });
        });
        let observer = Arc::new(LinkAgentObserveController::new(
            Arc::clone(&self.link),
            config.active_session_id.clone(),
            config.worker_token.clone(),
            Arc::clone(&self.own_summary),
            self.children.clone(),
            Arc::clone(&feature_note),
        ));
        let mut handlers = HostRequestHandlers::default();
        register_agent_message_host_handlers(sender, &mut handlers);
        register_agent_observe_host_handlers(observer, &mut handlers);
        self.register_kernel_notice_host_handlers(&mut handlers);
        self.register_goal_host_handlers(&mut handlers, &config.active_session_id, &feature_note);
        self.register_session_context_host_handlers(&mut handlers, &config.active_session_id);
        self.register_subagent_host_handlers(&mut handlers, &config.active_session_id);
        Some(handlers)
    }

    /// Goal control of any resident session (`rlm.goal.*`), routed through the supervisor link.
    fn register_goal_host_handlers(
        &self,
        handlers: &mut HostRequestHandlers,
        active_session_id: &str,
        feature_note: &FeatureNote,
    ) {
        let feature_note = Arc::clone(feature_note);
        let goal_link = Arc::clone(&self.link);
        let goal_session = active_session_id.to_string();
        handlers.register(
            "goal.control",
            bh_core::kernel::shared::host_handler(move |request| {
                let link = Arc::clone(&goal_link);
                let own_session = goal_session.clone();
                let feature_note = Arc::clone(&feature_note);
                async move {
                    let data = &request.data;
                    let target = data["session"].as_str().unwrap_or(&own_session);
                    let result = link
                        .request_success(
                            serde_json::json!({
                                "type": "goal_control",
                                "activeSessionId": target,
                                "op": data["op"],
                                "objective": data["objective"],
                                "tokenBudget": data["token_budget"],
                            }),
                            std::time::Duration::from_secs(30),
                        )
                        .await;
                    feature_note(
                        "goal_control",
                        if result.is_ok() {
                            "completed"
                        } else {
                            "failed"
                        },
                    );
                    result
                }
            }),
        );
    }

    /// Another session's model-visible context, read or replaced (`rlm.session.context` / `rlm.session.set_context`): the same daemon commands `/edit_context` uses, routed to the target's worker. Any resident session may be targeted, like goal control.
    fn register_session_context_host_handlers(
        &self,
        handlers: &mut HostRequestHandlers,
        active_session_id: &str,
    ) {
        let context_link = Arc::clone(&self.link);
        let context_session = active_session_id.to_string();
        handlers.register(
            "rlm.session.context",
            bh_core::kernel::shared::host_handler(move |request| {
                let link = Arc::clone(&context_link);
                let own_session = context_session.clone();
                async move {
                    let data = &request.data;
                    let target = data["session"].as_str().unwrap_or(&own_session);
                    let target = target.to_string();
                    let command = match data["op"].as_str() {
                        Some("get") => serde_json::json!({
                            "type": "get_session_context",
                            "activeSessionId": target,
                        }),
                        Some("set") => serde_json::json!({
                            "type": "set_session_context",
                            "activeSessionId": target,
                            "messages": data["messages"],
                        }),
                        // A user-role message into another session, exactly as if its user typed
                        // it: it starts a turn when the target is idle, otherwise it is queued
                        // (`steer` lands mid-turn, `followUp` after the turn).
                        Some("prompt") => serde_json::json!({
                            "type": "prompt",
                            "activeSessionId": target,
                            "message": data["message"],
                            "streamingBehavior": data["mode"].as_str().unwrap_or("followUp"),
                        }),
                        // Lift a session's queued-input suspension (left by an abort or a
                        // compaction) so its queued messages and new agent messages run again.
                        Some("resume") => serde_json::json!({
                            "type": "resume_queue",
                            "activeSessionId": target,
                        }),
                        // Compaction aborts the target's running turn first, so an agent never
                        // compacts itself this way (`compact.run()` does that at a turn boundary).
                        Some("compact") if target == own_session => {
                            anyhow::bail!("use compact.run() to compact this session")
                        }
                        Some("compact") => serde_json::json!({
                            "type": "compact",
                            "activeSessionId": target,
                            "customInstructions": data["instructions"],
                        }),
                        other => anyhow::bail!("unknown context op {other:?}"),
                    };
                    let mut reply = link
                        .request_success(command, std::time::Duration::from_secs(600))
                        .await?;
                    crate::provider_block_redaction::redact_context_provider_block_details(
                        &mut reply,
                    );
                    Ok(reply)
                }
            }),
        );
    }

    /// Workflow and subagent host requests, served only where this engine has an RLM subagent host.
    fn register_subagent_host_handlers(
        &self,
        handlers: &mut HostRequestHandlers,
        active_session_id: &str,
    ) {
        if let Some(host) = &self.children {
            use bh_core::kernel::shared::host_handler;
            let host = Arc::clone(host);
            let workflow_link = Arc::clone(&self.link);
            let workflow_session = active_session_id.to_string();
            handlers.register(
                "rlm.workflows.run",
                host_handler(move |mut request| {
                    let host = Arc::clone(&host);
                    let link = Arc::clone(&workflow_link);
                    let current_session = workflow_session.clone();
                    async move {
                        let input = request.data["input"].take();
                        let name = request.data["name"]
                            .as_str()
                            .ok_or_else(|| anyhow::anyhow!("workflow name must be a string"))?;
                        let target = request.data["targetSession"].as_str();
                        let interrupt = request.data["interrupt"].as_bool().unwrap_or(false);
                        let continue_turn = request.data["continueTurn"].as_bool().unwrap_or(false);
                        let wait = request.data["wait"].as_bool().unwrap_or(true);
                        let output = match target {
                            None => host.run_workflow(name, input).await?,
                            Some(target) if target == current_session => {
                                host.run_workflow(name, input).await?
                            }
                            Some(target) => {
                                let receipt = link
                                    .request_success(
                                        serde_json::json!({
                                            "type": "run_workflow",
                                            "activeSessionId": target,
                                            "name": name,
                                            "input": input,
                                            "interrupt": interrupt,
                                            "continueTurn": continue_turn,
                                        }),
                                        std::time::Duration::from_secs(30),
                                    )
                                    .await?;
                                if wait {
                                    let run_id =
                                        receipt.get("runId").and_then(Value::as_str).ok_or_else(
                                            || anyhow::anyhow!("workflow start returned no run id"),
                                        )?;
                                    loop {
                                        let status = link
                                            .request_success(
                                                serde_json::json!({
                                                    "type": "get_workflow_run",
                                                    "activeSessionId": target,
                                                    "runId": run_id,
                                                }),
                                                std::time::Duration::from_secs(30),
                                            )
                                            .await?;
                                        match status.get("state").and_then(Value::as_str) {
                                            Some("completed") => {
                                                break status.get("output").cloned().ok_or_else(
                                                    || {
                                                        anyhow::anyhow!(
                                                            "completed workflow returned no output"
                                                        )
                                                    },
                                                )?
                                            }
                                            Some("failed") => anyhow::bail!(
                                                "{}",
                                                status
                                                    .get("error")
                                                    .and_then(Value::as_str)
                                                    .unwrap_or("workflow failed")
                                            ),
                                            _ => {
                                                tokio::time::sleep(
                                                    std::time::Duration::from_millis(500),
                                                )
                                                .await;
                                            }
                                        }
                                    }
                                } else {
                                    receipt
                                }
                            }
                        };
                        Ok(serde_json::json!({"output":output}))
                    }
                }),
            );
            let status_link = Arc::clone(&self.link);
            handlers.register(
                "rlm.workflows.status",
                host_handler(move |request| {
                    let link = Arc::clone(&status_link);
                    async move {
                        let run_id = request.data["runId"]
                            .as_str()
                            .ok_or_else(|| anyhow::anyhow!("workflow run id must be a string"))?;
                        let target = request.data["targetSession"]
                            .as_str()
                            .ok_or_else(|| anyhow::anyhow!("target session must be a string"))?;
                        link.request_success(
                            serde_json::json!({
                                "type": "get_workflow_run",
                                "activeSessionId": target,
                                "runId": run_id,
                            }),
                            std::time::Duration::from_secs(30),
                        )
                        .await
                    }
                }),
            );
            let cwd = self.cwd();
            let project = cwd.clone();
            let agent_dir = self.config.agent_dir.clone();
            handlers.register(
                "rlm.workflows.list",
                host_handler(move |_| {
                    let cwd = project.clone();
                    let agent_dir = agent_dir.clone();
                    async move {
                        let names = tokio::task::spawn_blocking(move || {
                            bh_core::workflows::list(&cwd, &agent_dir)
                        })
                        .await??;
                        Ok(serde_json::json!({"names":names}))
                    }
                }),
            );
            let project = cwd.clone();
            let agent_dir = self.config.agent_dir.clone();
            handlers.register(
                "rlm.workflows.describe",
                host_handler(move |request| {
                    let cwd = project.clone();
                    let agent_dir = agent_dir.clone();
                    async move {
                        tokio::task::spawn_blocking(move || {
                            let name = request.data["name"]
                                .as_str()
                                .ok_or_else(|| anyhow::anyhow!("workflow name must be a string"))?;
                            Ok(serde_json::to_value(bh_core::workflows::load(
                                &cwd, &agent_dir, name,
                            )?)?)
                        })
                        .await?
                    }
                }),
            );
            handlers.register(
                "rlm.workflows.create",
                host_handler(move |mut request| {
                    let cwd = cwd.clone();
                    async move {
                        tokio::task::spawn_blocking(move || {
                            let definition =
                                serde_json::from_value(request.data["definition"].take())?;
                            let name = request.data["name"]
                                .as_str()
                                .ok_or_else(|| anyhow::anyhow!("workflow name must be a string"))?;
                            bh_core::workflows::create(&cwd, name, &definition)
                        })
                        .await??;
                        Ok(serde_json::json!({}))
                    }
                }),
            );
        }
    }

    /// The configured kernel cron wiring (the worker's shared store).
    pub(super) fn cron_wiring(
        &self,
    ) -> Option<bh_core::session_engine::runtime_wiring::KernelCronWiring> {
        self.config.cron_store.clone()
    }

    /// Arm a durable one-shot cron job at `at_ms` whose prompt is `marker`, then
    /// re-arm the scheduler so it gets a live timer (`drop_queued: false` keeps
    /// the queued-fire withdrawal a no-op). `None` outside a daemon worker.
    pub(super) async fn arm_one_shot_wake_job(
        &self,
        at_ms: u64,
        source: &str,
        label: &str,
        marker: &str,
    ) -> Option<String> {
        let wiring = self.cron_wiring()?;
        let binding = self.kernel_cron_binding()?;
        let job = wiring
            .store
            .create(&bh_core::cron::store::CreateAgentCronJobInput {
                active_session_id: binding.active_session_id.clone(),
                session_id: binding.session_id.clone(),
                session_file: binding.session_file.clone(),
                cwd: binding.cwd.clone(),
                source: Some(source.to_string()),
                label: Some(label.to_string()),
                prompt: marker.to_string(),
                schedule_text: format!(
                    "at {}",
                    bh_core::session::manager::format_iso(at_ms as i64)
                ),
                now: Some(crate::util::now_ms()),
                ..Default::default()
            })
            .ok()?;
        if let Some(hook) = &wiring.mutation_hook {
            hook(
                bh_core::session_engine::host_requests::RlmHeartbeatMutation {
                    job: job.clone(),
                    drop_queued: false,
                },
            )
            .await;
        }
        Some(job.id)
    }

    /// The kernel cron binding: the live active session id plus the
    /// durable id + file from the header. `None` outside a daemon worker.
    pub(super) fn kernel_cron_binding(
        &self,
    ) -> Option<bh_core::session_engine::runtime_wiring::KernelCronBinding> {
        let active_session_id = self
            .config
            .supervisor_link
            .as_ref()?
            .active_session_id
            .clone();
        let file = self
            .session_file
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone()?;
        let header = bh_core::session::manager::read_session_header(&file)?;
        Some(bh_core::session_engine::runtime_wiring::KernelCronBinding {
            active_session_id,
            session_id: header.id,
            session_file: file.display().to_string(),
            cwd: self.cwd().display().to_string(),
        })
    }

    /// The live queue-delivery modes: read under a scoped lock (a std guard
    /// must never ride an await).
    fn live_queue_modes(
        &self,
    ) -> (
        Option<bh_agent::agent::QueueMode>,
        Option<bh_agent::agent::QueueMode>,
    ) {
        let delivery_modes = self.queue_modes.lock().expect("queue modes");
        (
            delivery_modes.0.as_deref().and_then(Self::queue_mode),
            delivery_modes.1.as_deref().and_then(Self::queue_mode),
        )
    }

    /// The session's stream reads its target from the live slot: `set_model`
    /// swaps it so the built session follows without a rebuild, and the
    /// live-auth resolver overlays fresh request auth from the credential
    /// store on every provider call (the TS streamFn's per-call
    /// `getApiKeyAndHeaders`): a `/login` from another process or an OAuth
    /// refresh at expiry serves the next request without a restart. A
    /// resolution for a dead engine (the session torn down) fails the call
    /// with the resolution error: no stale captured pair ever streams.
    fn live_auth_stream_fn(&self) -> bh_agent::stream::StreamFn {
        self.rebuild_request_auth_registry();
        let live_auth = {
            let weak = self
                .self_weak
                .lock()
                .expect("engine self-weak lock")
                .clone();
            std::sync::Arc::new(move |model: &Model| {
                let Some(engine) = weak.as_ref().and_then(std::sync::Weak::upgrade) else {
                    return bh_core::models::ResolvedRequestAuth::default();
                };
                engine.resolve_request_auth(model)
            })
        };
        switchable_stream_fn_with_live_auth(std::sync::Arc::clone(&self.provider_target), live_auth)
    }

    /// Install the build's serving target in the live slot.
    async fn install_serving_target(&self, model: &Model) {
        {
            // The build's slot install serializes with the other slot
            // writers' fence (`set_model`, the failover switch and
            // restore, the image-route apply/clear): the lock is
            // acquired by yielding, never by blocking this worker: the
            // holders run synchronous store I/O, so a blocking acquire
            // on an async path would stall the executor for that span.
            let _reload_serialized = loop {
                match self.reload_lock.try_lock() {
                    Ok(guard) => break guard,
                    Err(std::sync::TryLockError::WouldBlock) => {}
                    // The poisoned error CARRIES the acquired guard (the
                    // panicking holder is gone, the lock is free): recover
                    // it — a fresh .lock() here would wait on the guard
                    // this match's scrutinee still holds.
                    Err(std::sync::TryLockError::Poisoned(poison)) => break poison.into_inner(),
                }
                // Park, never hot-spin: the lock's holders run
                // synchronous store I/O, and yield_now would leave this
                // task immediately runnable through all of it.
                tokio::time::sleep(std::time::Duration::from_millis(10)).await;
            };
            let mut target = self.provider_target.write().expect("provider target lock");
            // The daemon's only stream is the live-auth seam, which
            // re-resolves request auth on every provider call; the
            // slot's auth half is write-only here, so the build
            // installs the model and the service tier only.
            *target = Some(ProviderTarget {
                service_tier: *self.service_tier.read().expect("service tier lock"),
                api_key: None,
                model: model.clone(),
                headers: None,
            });
        }
    }

    /// Open (or reuse a failed build's) agent inbox over the session's own
    /// artifact dir, so a restart replays.
    fn open_session_inbox(
        &self,
        session_file: Option<&std::path::Path>,
    ) -> std::sync::Arc<bh_core::session_engine::inbox::SessionInbox> {
        // The session's agent inbox (the worker's notice sink routes
        // `bash.completed`/`factory.progress` into it; the kernel reads
        // it through `rlm.inbox.*`): the journal lives in the session's
        // own artifact dir — the same per-session dir the kernel state
        // and the harness state use — so a restart replays.
        let inbox_dir = session_file
            .and_then(bh_core::session_engine::harness_digest::session_artifact_dir_for_log);
        // A failed build leaves its published store behind: the next
        // attempt over the same journal reuses it instead of racing a
        // fresh open's compaction against its appends.
        let inbox = bh_core::session_engine::inbox::SessionInbox::open_or_reuse(
            self.inbox().as_ref(),
            inbox_dir.as_deref(),
        );
        if let Some(hook) = self.inbox_read_hook() {
            inbox.set_read_hook(hook);
        }
        self.set_inbox(std::sync::Arc::clone(&inbox));
        inbox
    }

    /// The engine session stays non-persisted (the worker owns the durable
    /// file); the configured session dir leads, the file's parent is the
    /// fallback.
    fn in_memory_session_manager(
        &self,
        cwd: &std::path::Path,
        session_file: Option<&std::path::Path>,
    ) -> bh_core::session::manager::SessionManager {
        let mut session_manager = match self
            .config
            .session_dir
            .as_deref()
            .or_else(|| session_file.and_then(std::path::Path::parent))
        {
            Some(session_dir) => {
                bh_core::session::manager::SessionManager::in_memory_in_session_dir(
                    cwd,
                    session_dir,
                )
            }
            None => bh_core::session::manager::SessionManager::in_memory(cwd),
        };
        // The in-memory manager takes the durable file's header id, as TS's engine opened the
        // durable file: provider requests key prompt caching, Codex socket reuse, and session
        // headers on it, so it must survive a resume in a new worker, a replacement build, and
        // a daemon restart. A pathless session keeps the manager's own id.
        if let Some(header) = session_file.and_then(bh_core::session::manager::read_session_header)
        {
            session_manager.new_session(&bh_core::session::manager::NewSessionOptions {
                id: Some(header.id),
                ..Default::default()
            });
        }
        session_manager
    }

    /// Session telemetry: the composition root is this worker; the create's
    /// opt-out rides the engine config. Sinks resolve in `build_client`.
    fn session_telemetry_wiring(
        &self,
        create_resources: &crate::agent_engine::CreateSessionResources,
    ) -> Option<bh_core::session_engine::telemetry::TelemetryWiring> {
        (self.config.telemetry_disabled != Some(true)).then(|| {
            let settings =
                bh_core::settings::SettingsManager::create(self.cwd(), &self.config.agent_dir);
            bh_core::session_engine::telemetry::TelemetryWiring {
                client: bh_core::session_engine::telemetry::build_client(
                    &settings,
                    &self.config.agent_dir,
                ),
                execution_mode: create_resources.execution_mode.clone(),
                now: None,
                telemetry_enabled: Some(
                    bh_core::session_engine::telemetry::telemetry_enabled_switch(
                        &self.cwd(),
                        &self.config.agent_dir,
                    ),
                ),
            }
        })
    }

    /// The stop-after-turn hook: after a tool round, yield the turn to
    /// auto-compaction when the threshold is crossed.
    fn threshold_stop_hook(&self) -> bh_agent::agent_loop::ShouldStopAfterTurnFn {
        let session = Arc::downgrade(&self.session);
        let target = Arc::clone(&self.provider_target);
        let yielded = Arc::clone(&self.threshold_yielded);
        let enabled = Arc::clone(&self.threshold_checks_enabled);
        Arc::new(move |context| {
            let session = session.clone();
            let target = Arc::clone(&target);
            let yielded = Arc::clone(&yielded);
            let enabled = Arc::clone(&enabled);
            Box::pin(async move {
                if context.tool_results.is_empty() || !enabled.load(Ordering::SeqCst) {
                    return Ok(false);
                }
                let Some(session) = session.upgrade() else {
                    return Ok(false);
                };
                let engine = session.lock().await.clone();
                let Some(engine) = engine else {
                    return Ok(false);
                };
                // Capture the actual serving model before AgentEnd clears a routed override.
                let model = target
                    .read()
                    .expect("provider target lock")
                    .as_ref()
                    .map(|target| target.model.clone());
                let Some(model) = model else { return Ok(false) };
                let agent = engine.session.agent();
                let thinking = match agent.model_override() {
                    Some(route) => route.thinking_level,
                    None => agent.state().await.thinking_level,
                };
                let messages = context
                    .context
                    .messages
                    .iter()
                    .filter_map(|message| serde_json::to_value(message).ok())
                    .filter_map(|value| serde_json::from_value(value).ok())
                    .collect::<Vec<_>>();
                let due = engine
                    .session
                    .check_auto_compaction(&messages, &model, thinking)
                    .await;
                if due {
                    yielded.store(true, Ordering::SeqCst);
                }
                Ok(due)
            })
        })
    }

    async fn build_session(&self, model: &Model) -> anyhow::Result<CoreSessionEngine> {
        let agent_model =
            json_round_trip(model).ok_or_else(|| anyhow::anyhow!("model conversion failed"))?;
        // The live queue-delivery modes: read under a scoped lock (a std
        // guard must never ride the awaits below).
        let (steering_mode, follow_up_mode) = self.live_queue_modes();
        let create_resources = self
            .create_resources
            .read()
            .expect("create resources lock")
            .clone();

        // The session's stream reads its target from the live slot:
        // `set_model` swaps it so the built session follows without a
        // rebuild, and the live-auth resolver overlays fresh request auth
        // from the credential store on every provider call (the TS
        // streamFn's per-call `getApiKeyAndHeaders`): a `/login` from
        // another process or an OAuth refresh at expiry serves the next
        // request without a restart. A resolution for a dead engine (the
        // session torn down) fails the call with the resolution error —
        // no stale captured pair ever streams.
        self.rebuild_request_auth_registry();
        let stream_fn = self.live_auth_stream_fn();
        self.install_serving_target(model).await;
        if let Some(session_dir) = &self.config.session_dir {
            std::fs::create_dir_all(session_dir)?;
        }
        let cwd = self.cwd();
        let session_file = self
            .session_file
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone();
        let inbox = self.open_session_inbox(session_file.as_deref());
        let session_manager = self.in_memory_session_manager(&cwd, session_file.as_deref());
        if let Some(children) = &self.children {
            children.set_model(format!("{}/{}", model.provider, model.id));
        }
        let telemetry = self.session_telemetry_wiring(&create_resources);
        // Bound before the awaited build: the purge-clone must not hold the lock guard across the
        // await.
        let queued_goal_context_purge = self
            .goal_queue_purge
            .lock()
            .expect("goal queue purge lock")
            .clone();
        let rlm_usage_store = self
            .rlm_usage_store
            .lock()
            .expect("rlm usage store lock")
            .clone();
        let progress_note_emit = self
            .progress_note_emit
            .lock()
            .expect("progress note emit lock")
            .clone();
        // The kernel's last live background `bash()` handle settling
        // (or a mid-run teardown) retries the owed continuations. No
        // registered arc wires nothing.
        let on_background_work_settled = self
            .self_weak
            .lock()
            .expect("engine self weak lock")
            .clone()
            .map(|weak| {
                std::sync::Arc::new(move || {
                    if let Some(engine) = weak.upgrade() {
                        engine.retry_owed_goal_continuation();
                        engine.retry_owed_autonomous_continuation();
                    }
                }) as bh_core::kernel::shared::BackgroundWorkSettledCallback
            });
        // The semantic-edge identity stamped by `configure_rlm_identity`
        // (the create's provenance): every build's recorder reopens the
        // same ledger, so a rebuild replays instead of re-registering.
        let semantic_edges = self
            .semantic_identity
            .lock()
            .expect("semantic identity lock")
            .clone();
        let on_late_sent_agent_message = self
            .late_agent_message_sink
            .lock()
            .expect("late agent message sink lock")
            .clone();
        bh_core::session_engine::engine::create_session(SessionEngineConfig {
            on_late_sent_agent_message,
            semantic_edges,
            telemetry,
            cwd,
            // TS settings.imageModel routing: the daemon owns the routing;
            // the headless surfaces pass `None` to keep their own.
            image_model_router: None,
            agent_dir: self.config.agent_dir.clone(),
            mcp_manager: Some(std::sync::Arc::clone(&self.mcp)),
            model: Some(agent_model),
            thinking_level: Some(map_thinking_level(self.effective_thinking())),
            stream_fn: Some(stream_fn),
            // Model tools: `python_repl` only; the engine adds the kernel-backed `python_repl` tool itself.
            tools: vec![],
            custom_system_prompt: create_resources.system_prompt,
            prompt_guidelines: create_resources.append_system_prompt,
            generic_mcp_servers: vec![],
            allow_recursion: None,
            session_manager: Some(session_manager),
            extra_host_handlers: self.extra_host_handlers(),
            conversation_log_path: session_file,
            additional_skill_paths: create_resources.skills,
            additional_prompt_paths: create_resources.prompt_templates,
            extra_builtin_skill_overrides: vec![],
            rlm_subagent_host: self.children.clone().map(|children| {
                children as Arc<dyn bh_core::session_engine::rlm_host::RlmSubagentHost>
            }),
            inbox: Some(inbox),
            rlm_usage_store,
            progress_note_emit,
            rlm_depth: Some(self.rlm_depth.load(std::sync::atomic::Ordering::Relaxed)),
            factory_child: self
                .factory_child
                .load(std::sync::atomic::Ordering::Relaxed),
            // The worker session runs under the daemon scheduler and its wake-ups.
            daemonless: false,
            model_info: Some(model.clone()),
            // Prewarm; the depth gate keeps subagent workers lazy.
            kernel_ready_gate: None,
            prewarm_ipython_kernel: Some(true),
            on_background_work_settled,
            bash_notice_wake: None,
            // The worker-installed purge withdraws queued minted continuations.
            queued_goal_context_purge,
            // The steering lane owns the stop hooks (a queued steer cuts the next turn).
            queued_steering_probe: self.config.queued_steering_probe.clone(),
            should_stop_after_turn: Some(self.threshold_stop_hook()),
            // Seeded from settings at create; the live switch updates the slot ahead of any later
            // build.
            steering_mode,
            follow_up_mode,
            // The shared scheduled-jobs store with the identity the kernel binding needs; enriched
            // per build.
            cron_store: self.cron_wiring().map(|mut wiring| {
                wiring.binding = self.kernel_cron_binding().or(wiring.binding);
                wiring
            }),
        })
        .await
        .inspect(|engine| {
            // A queue-mode switch that landed mid-build wrote only the live slot: re-apply the
            // modes so the first build never serves a stale one.
            let (steering_mode, follow_up_mode) = self.live_queue_modes();
            if let Some(mode) = steering_mode {
                engine.session.agent().set_steering_mode(mode);
            }
            if let Some(mode) = follow_up_mode {
                engine.session.agent().set_follow_up_mode(mode);
            }
        })
    }
}

/// The restored prompt context up to the admission boundary, and the ids of
/// the user rows admitted after it (replayed into persistence).
fn replay_prompt_context(
    prompt_context_boundary: Option<&PromptContextBoundary>,
    entries: Option<&[bh_types::session::FileEntry]>,
) -> anyhow::Result<(Option<Vec<bh_types::session::AgentMessage>>, Vec<String>)> {
    let mut admitted_user_ids = Vec::new();
    if std::env::var_os("PA_COMPACTION_TRACE").is_some() {
        bh_core::session_engine::compaction_trace::trace(
            "daemon.lazy_restore_boundary",
            &serde_json::json!({
                "kind": match &prompt_context_boundary {
                    Some(PromptContextBoundary::Empty) => "empty",
                    Some(PromptContextBoundary::Leaf(_)) => "leaf",
                    None => "unset",
                },
                "retainedUserRows": entries.map_or(0, |entries| entries.iter().filter(|entry|
                    matches!(entry, bh_types::session::FileEntry::Message {
                        message: bh_types::session::AgentMessage::User(_), ..
                    })).count()),
            }),
        );
    }
    let prompt_context = match prompt_context_boundary {
        Some(boundary) => {
            let mut after_boundary = matches!(boundary, PromptContextBoundary::Empty);
            if let Some(entries) = entries {
                for entry in entries {
                    if after_boundary {
                        if let Some(id) = entry.id().filter(|_| {
                            matches!(
                                entry,
                                bh_types::session::FileEntry::Message {
                                    message: bh_types::session::AgentMessage::User(_),
                                    ..
                                }
                            )
                        }) {
                            admitted_user_ids.push(id.to_string());
                        }
                    } else if matches!(boundary, PromptContextBoundary::Leaf(leaf)
                        if entry.id() == Some(leaf.as_str()))
                    {
                        after_boundary = true;
                    }
                }
            }
            match boundary {
                PromptContextBoundary::Leaf(leaf) => {
                    anyhow::ensure!(
                        after_boundary,
                        "prompt context boundary {leaf} is absent from the retained transcript"
                    );
                    Some(
                        bh_core::session::build_session_context(
                            entries.expect("a found boundary has entries"),
                            Some(leaf),
                        )
                        .messages,
                    )
                }
                PromptContextBoundary::Empty => Some(Vec::new()),
            }
        }
        None => None,
    };
    if std::env::var_os("PA_COMPACTION_TRACE").is_some() {
        bh_core::session_engine::compaction_trace::trace(
            "daemon.lazy_restore_context",
            &serde_json::json!({
                "priorUserRows": prompt_context.as_ref().map(|messages| messages.iter().filter(|message|
                    matches!(message, bh_types::session::AgentMessage::User(_))).count()),
                "replayedUserRows": admitted_user_ids.len(),
            }),
        );
    }
    Ok((prompt_context, admitted_user_ids))
}

/// What the durable store holds for a lazily built session.
struct DurableSession {
    pending_branch: Option<Vec<bh_types::session::FileEntry>>,
    seed: Option<bh_core::goals::GoalState>,
    window: Option<bh_core::session::window::WindowedSessionStore>,
    branch: Option<Vec<bh_types::session::FileEntry>>,
}
