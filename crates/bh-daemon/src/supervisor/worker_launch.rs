//! Launching a brand-new worker for a create command: the create's validation
//! and durable form, the spawn + connect + create handshake, and the
//! bookkeeping that follows a validated create.

use super::routing::WORKER_REQUEST_TIMEOUT_MS;
use super::supervision::SpawnedWorker;
use super::worker_lifecycle::RosterFamilySeedOwner;
use super::{
    anyhow, create_command_payload, json, persist_worker, socket, util, Arc, DaemonCommand,
    DaemonWorkerDescriptor, DaemonWorkerLifecycle, DurableDaemonCreateCommand,
    EngineModelSelection, Map, Ordering, Path, ResidentWorker, Result, RouteAdmission, Supervisor,
    TempSync, TypedCreateRejection, Value, WorkerTransition,
};
use crate::protocol::{string_or_empty, DaemonResponse};

/// A create command validated and resolved into what the launch needs.
struct CreatePlan {
    no_session: Option<bool>,
    session_path: Option<String>,
    session_dir: Option<String>,
    telemetry_disabled: Option<bool>,
    /// The `create` fields a respawned worker replays.
    durable_rest: serde_json::Map<String, Value>,
    /// The client's launch env (TS `launchEnv`), re-filtered on receipt (the
    /// socket peer is untrusted). In-memory only; the lifetime is documented
    /// on the `ResidentWorker::launch_env` field.
    launch_env: Option<std::collections::BTreeMap<String, String>>,
}

fn thinking_from_config(
    config: Option<&serde_json::Map<String, Value>>,
) -> Result<Option<bh_types::ai::ModelThinkingLevel>> {
    match config.and_then(|config| config.get("thinking")) {
        None => Ok(None),
        Some(Value::String(level)) => match bh_ai::models::thinking_level_from_str(level) {
            Some(level) => Ok(Some(level)),
            None => Err(anyhow!(
                "Invalid thinking level \"{level}\". Valid values: off, minimal, low, medium, high, xhigh, max"
            )),
        },
        Some(_) => Err(anyhow!("Invalid thinking level: expected a string")),
    }
}

/// The working directory a create opens in: an explicit `cwd`, else the saved
/// session's, else the supervisor's. A path-only reopen follows the session,
/// not the supervisor's launch directory, so the returned session path is
/// pinned absolute before the worker's process cwd can change it.
/// Explicit-cwd creates retain their existing relative-path semantics.
fn resolve_create_cwd(
    session_path: Option<&String>,
    explicit_cwd: Option<&str>,
) -> Result<(Option<String>, String)> {
    let session_path = match (session_path, explicit_cwd) {
        (Some(path), None) => Some(
            std::path::absolute(crate::paths::expand_tilde(path)?)?
                .to_string_lossy()
                .into_owned(),
        ),
        _ => session_path.cloned(),
    };
    let saved_cwd = if explicit_cwd.is_none() {
        session_path
            .as_deref()
            .filter(|path| Path::new(path).is_file())
            .and_then(|path| crate::session_store::read_session_info(Path::new(path)))
            .map(|info| info.cwd)
            .filter(|cwd| !cwd.is_empty())
    } else {
        None
    };
    if let Some(cwd) = saved_cwd.as_ref().filter(|cwd| !Path::new(cwd).is_dir()) {
        return Err(anyhow!(
            "Saved session directory is unavailable: {cwd}. Supply an explicit cwd to reopen elsewhere."
        ));
    }
    let cwd = explicit_cwd
        .map(str::to_string)
        .or(saved_cwd)
        .or_else(|| {
            std::env::current_dir()
                .ok()
                .map(|p| p.to_string_lossy().to_string())
        })
        .unwrap_or_else(|| "/".to_string());
    Ok((session_path, cwd))
}

impl CreatePlan {
    fn from_create(create: &DaemonCommand) -> Result<Self> {
        let DaemonCommand::Create {
            session_path,
            continue_recent,
            no_session,
            name,
            config,
            telemetry_disabled,
            runtime_metadata,
            env,
            launch_env,
            ..
        } = create
        else {
            return Err(anyhow!("launch_worker requires a create command"));
        };
        let config_object = config.as_ref().and_then(Value::as_object);
        let config_str = |key: &str| {
            config_object
                .and_then(|config| config.get(key))
                .and_then(Value::as_str)
        };
        let (session_path, cwd) = resolve_create_cwd(session_path.as_ref(), config_str("cwd"))?;
        let session_dir = config_str("sessionDir").map(str::to_string);
        let script = config_str("script");
        // Explicit model selection from the create config: carried into the durable
        // create command so respawned workers resolve the same model and thinking level.
        let model_selection = EngineModelSelection {
            provider: config_str("provider").map(str::to_string),
            model: config_str("model").map(str::to_string),
            api_key: config_str("apiKey").map(str::to_string),
            thinking: thinking_from_config(config_object)?,
        };
        if *no_session == Some(true) && session_path.is_some() {
            return Err(anyhow!(
                "Session cannot be both no-session and session-pathed"
            ));
        }
        // `continueRecent` is refused: a create must name its session (a sanctioned
        // divergence from the TS arm, which resolves the newest saved session for the cwd).
        if *continue_recent == Some(true) {
            return Err(anyhow!(
                "continueRecent is not supported: pass sessionPath to reopen a session, or open one through the agents view"
            ));
        }
        let mut durable_rest = serde_json::Map::new();
        durable_rest.insert("cwd".to_string(), json!(cwd));
        if let Some(session_dir) = &session_dir {
            durable_rest.insert("sessionDir".to_string(), json!(session_dir));
        }
        if let Some(name) = name {
            durable_rest.insert("name".to_string(), json!(name));
        }
        if let Some(script) = script {
            durable_rest.insert("script".to_string(), json!(script));
        }
        if let Some(provider) = &model_selection.provider {
            durable_rest.insert("provider".to_string(), json!(provider));
        }
        if let Some(model) = &model_selection.model {
            durable_rest.insert("model".to_string(), json!(model));
        }
        if let Some(api_key) = &model_selection.api_key {
            durable_rest.insert("apiKey".to_string(), json!(api_key));
        }
        if let Some(thinking) = model_selection.thinking {
            durable_rest.insert("thinking".to_string(), json!(thinking.wire_name()));
        }
        // RLM recursion identity, the session flags, and the create-time scope (`models`)
        // ride the durable create command so a respawned worker replays the same session.
        for key in [
            "rlmDepth",
            "rlmMaxDepth",
            "parentSessionPath",
            "models",
            // The scripted-parent verification seam: a dropped key leaves
            // spawned children scriptless.
            "childScript",
            // The semantic-edge spawn anchor rides the durable create so a
            // respawned child keeps its provenance (its ledger
            // re-registers idempotently either way).
            "spawnedByRequestId",
            "systemPrompt",
            "appendSystemPrompt",
            "skills",
            "promptTemplates",
            "autonomous",
            "executionMode",
        ] {
            if let Some(value) = config_object.and_then(|config| config.get(key)) {
                durable_rest.insert(key.to_string(), value.clone());
            }
        }
        // The allowlisted client env (the pane identity, e.g. Herdr's `HERDR_*`) is
        // re-filtered here (the socket peer is untrusted) and rides the durable create
        // command: the worker resolves its session's pane identity from the create
        // payload, never from this supervisor process's boot environment, and a
        // respawned worker re-receives the same identity.
        let client_env = env
            .as_ref()
            .map(crate::herdr::filter_client_env)
            .filter(|env| !env.is_empty());
        if let Some(client_env) = client_env {
            durable_rest.insert("env".to_string(), serde_json::to_value(client_env)?);
        }
        // A child's RLM identity rides the durable create command too, so a
        // respawned or adopted child stays identifiable for ledger appends, and
        // the whole subagent runtime identity keeps its roster identity
        // (parentPath#childId).
        if let Some(runtime_metadata) = runtime_metadata {
            if let Some(value) = runtime_metadata.get("rlmChildId") {
                durable_rest.insert("rlmChildId".to_string(), value.clone());
            }
            durable_rest.insert("runtimeMetadata".to_string(), runtime_metadata.clone());
        }
        Ok(Self {
            no_session: *no_session,
            session_path,
            session_dir,
            telemetry_disabled: telemetry_disabled.and(Some(true)),
            durable_rest,
            launch_env: launch_env
                .clone()
                .map(bh_types::daemon::launch_env::collect_launch_env)
                .filter(|env| !env.is_empty()),
        })
    }
}

impl Supervisor {
    /// Launch a brand-new worker for a create command.
    pub(crate) async fn launch_worker(
        self: &Arc<Self>,
        create: &DaemonCommand,
        owner_client_id: Option<String>,
        family_seed_owner: RosterFamilySeedOwner,
    ) -> Result<(Arc<ResidentWorker>, Value)> {
        // The shutdown gate: a create dispatched while the supervisor is
        // stopping must never launch a worker the stop pass would miss (a
        // late create racing a shutdown would otherwise orphan its worker
        // process). The command surfaces the same failure as any refused
        // create.
        if self.shutting_down.load(Ordering::SeqCst) {
            return Err(anyhow!("Supervisor is shutting down"));
        }
        let plan = CreatePlan::from_create(create)?;
        let worker_id = util::new_display_id();
        let descriptor_path = self.descriptor_dir.join(format!("{worker_id}.json"));
        let no_session = plan.no_session;
        let launch_env = plan.launch_env.clone();
        let descriptor = self.new_worker_descriptor(plan, &worker_id, owner_client_id);
        let resident = ResidentWorker::new(worker_id.clone(), descriptor, descriptor_path.clone());
        // Claim before registration can observe the newly inserted resident.
        resident.roster_family_seed_owned_by_create.store(
            matches!(family_seed_owner, RosterFamilySeedOwner::Create),
            Ordering::SeqCst,
        );
        // TS stores `worker.launchEnv` before the spawn.
        resident.set_launch_env(launch_env);
        // Register the resident before spawning: the worker's boot self-registration must
        // find its identity in the registry (registration races the create replay).
        self.registry.insert(Arc::clone(&resident)).await;
        // An owner whose last connection closed before this insert was
        // missed by its disconnect scan; the arm checks the owner itself.
        self.schedule_owned_worker_cleanup(&resident).await;
        let (child, create_summary) = self.create_on_new_worker(&resident, no_session).await?;
        self.record_created_worker(&resident, &create_summary)
            .await?;
        // The create completed with a validated session identity: client commands may
        // now be routed to this worker — nothing overtakes the session's create.
        resident.transition(WorkerTransition::SessionReady);
        let pid = child.id().unwrap_or(0);
        self.spawn_monitor(Arc::clone(&resident), Some(child), u64::from(pid), None);
        Ok((resident, create_summary))
    }

    fn new_worker_descriptor(
        &self,
        plan: CreatePlan,
        worker_id: &str,
        owner_client_id: Option<String>,
    ) -> DaemonWorkerDescriptor {
        let worker_socket = socket::worker_socket_path(&self.options.socket_path, worker_id);
        let now = util::now_iso();
        let recovery_journal_path = self.descriptor_dir.join(format!(
            "{worker_id}{}",
            crate::journal::RECOVERY_JOURNAL_SUFFIX
        ));
        DaemonWorkerDescriptor {
            version: 2,
            worker_id: worker_id.to_string(),
            pid: 0,
            process_start_id: None,
            socket_path: worker_socket.to_string_lossy().to_string(),
            recovery_journal_path: recovery_journal_path.to_string_lossy().to_string(),
            orphan_process_journal_path: Some(
                crate::journal::orphan_journal_path(&self.descriptor_dir, worker_id)
                    .to_string_lossy()
                    .to_string(),
            ),
            supervisor_socket_path: self.options.socket_path.to_string_lossy().to_string(),
            authentication_token: uuid::Uuid::new_v4().to_string(),
            worker_instance_id: Some(uuid::Uuid::new_v4().to_string()),
            root_active_session_id: worker_id.to_string(),
            owner_client_id,
            root_session_id: None,
            session_file: plan.session_path.clone(),
            session_dir: plan.session_dir,
            // TS main.ts `telemetryDisabled`: only ever `Some(true)`
            // (the enabled case stays absent on the wire).
            telemetry_disabled: plan.telemetry_disabled,
            created_at: now.clone(),
            updated_at: now,
            lifecycle: DaemonWorkerLifecycle::Starting,
            create_command: DurableDaemonCreateCommand {
                session_path: plan.session_path,
                no_session: plan.no_session,
                rest: plan.durable_rest,
            },
            consecutive_failures: 0,
            stop_requested_at: None,
            archive_on_stop: None,
            last_failure_at: None,
            last_error: None,
            rest: Map::default(),
        }
    }

    /// Spawn the resident's process, connect it, and run the create on it. A
    /// failed launch never leaves its half-registered resident behind: a later
    /// stale-id rebind (or resolve) must not select a worker that cannot
    /// route, and the half-launched worker's descriptor dies with the launch
    /// so a restart cannot adopt it and replay a create the client was told
    /// failed.
    async fn create_on_new_worker(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        no_session: Option<bool>,
    ) -> Result<(SpawnedWorker, Value)> {
        let deadline = self.connect_deadline();
        // The spawn record rides the unsynced TS `persistWorker` shape on this fresh create
        // (the relaunch paths keep the synced persist).
        let mut child = match self
            .spawn_worker_process(resident, deadline, TempSync::Unsynced)
            .await
        {
            Ok(child) => child,
            Err(error) => {
                self.abandon_launch(resident, None).await;
                return Err(error);
            }
        };
        if let Err(error) = self.connect_worker(resident, deadline).await {
            self.abandon_launch(resident, Some(&mut child)).await;
            return Err(error);
        }
        let create_payload = {
            let descriptor = resident.descriptor.lock().await;
            create_command_payload(&descriptor.create_command)
        };
        let response = match self
            .route_command_typed(
                resident,
                "create",
                create_payload,
                WORKER_REQUEST_TIMEOUT_MS,
                RouteAdmission::SupervisorInternal,
            )
            .await
        {
            Ok(response) => response,
            Err(error) => {
                // The connected child dies with the failed create: an unmanaged survivor
                // would keep the session file while a retry mints a second worker over it.
                self.abandon_launch(resident, Some(&mut child)).await;
                return Err(error);
            }
        };
        if !response.success {
            self.abandon_launch(resident, Some(&mut child)).await;
            return Err(self.create_rejection(response));
        }
        // The create response is authoritative: a sessioned create must carry a non-empty
        // session file; `no_session` creates are in-memory by design.
        let create_summary = response
            .data
            .unwrap_or_else(|| json!({ "id": resident.worker_id.clone() }));
        if no_session != Some(true) && string_or_empty(create_summary.get("sessionFile")).is_empty()
        {
            // Never leave the spawned worker behind a degraded create: the shutdown is
            // graceful, and the awaited kill reaps the child (the monitor that would
            // own it is not spawned yet).
            let _ = self.stop_worker(resident).await;
            let _ = child.kill().await;
            let _ = std::fs::remove_file(&resident.descriptor_path);
            return Err(anyhow!("session worker create returned no session file"));
        }
        Ok((child, create_summary))
    }

    /// Undo a launch that failed before its create completed: kill the
    /// process if one was spawned, drop the resident from the registry, and
    /// retire its descriptor.
    async fn abandon_launch(
        &self,
        resident: &Arc<ResidentWorker>,
        child: Option<&mut SpawnedWorker>,
    ) {
        if let Some(child) = child {
            let _ = child.kill().await;
        }
        self.registry.remove(&resident.worker_id).await;
        let _ = std::fs::remove_file(&resident.descriptor_path);
    }

    /// The error for a worker's refused create. A typed worker rejection
    /// relays verbatim (the typed text is the user-facing refusal); the wrap
    /// stays for untyped failures.
    fn create_rejection(&self, response: DaemonResponse) -> anyhow::Error {
        let Some(error_info) = response.error_info else {
            return anyhow!(
                "session worker create failed: {}",
                response.error.unwrap_or_default()
            );
        };
        let message = response.error.unwrap_or_default();
        // The typed rejection's text is multi-line; the log keeps one record per
        // line, so only its headline rides the log line.
        let headline = message.lines().next().unwrap_or_default();
        match &error_info {
            bh_types::daemon::DaemonErrorInfo::SessionAlreadyActive {
                session_path,
                active_session_id,
            } => self.log_line(&format!(
                "create refused: session file {session_path} is already active{} — {headline}",
                active_session_id
                    .as_deref()
                    .map_or_default(|id| format!(" in {id}")),
            )),
            _ => self.log_line(&format!("create refused — {headline}")),
        }
        TypedCreateRejection {
            message,
            error_info,
        }
        .into()
    }

    /// Fold the validated create's identity into the descriptor and the
    /// binding table.
    async fn record_created_worker(
        &self,
        resident: &Arc<ResidentWorker>,
        create_summary: &Value,
    ) -> Result<()> {
        let mut descriptor = resident.descriptor.lock().await;
        descriptor.lifecycle = DaemonWorkerLifecycle::Ready;
        // TS clears `launchEnv` at ready; an owned worker keeps it
        // for its recovery relaunch until ownership clears.
        if descriptor.owner_client_id.is_none() {
            resident.clear_launch_env();
        }
        descriptor.root_session_id = create_summary
            .get("sessionId")
            .and_then(Value::as_str)
            .map(str::to_string);
        // An empty session file (an in-memory `no_session` session) must not overwrite
        // the descriptor's identity: the durable create stays pathless so a respawned
        // worker replays the session as in-memory.
        if let Some(session_file) =
            Some(string_or_empty(create_summary.get("sessionFile"))).filter(|file| !file.is_empty())
        {
            descriptor.session_file = Some(session_file.clone());
            // The durable create command must reopen the same session file on relaunch,
            // or a respawned worker would create a fresh session and lose history.
            descriptor.create_command.session_path = Some(session_file);
        }
        // The binding table learns the durable identity here: a create over a session
        // file another worker owned supersedes the old id, and the notification tells
        // attached clients to rebind.
        self.record_session_binding(
            &resident.worker_id,
            descriptor.root_session_id.as_deref(),
            descriptor.session_file.as_deref(),
        );
        persist_worker(&resident.descriptor_path, &descriptor)
    }
}
