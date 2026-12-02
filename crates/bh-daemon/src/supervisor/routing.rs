//! Command routing between clients and workers: the route tables, the
//! per-request deadlines, and the worker-not-connected refusal.
use super::{
    anyhow, json, mpsc, oneshot, response_failure, Arc, DaemonCommand, DaemonResponse, Duration,
    ResidentWorker, Result, RosterFamilySeedOwner, RouteAdmission, Supervisor, Value, WorkerReply,
    WorkerRequest,
};
use anyhow::Context as _;

/// The route-level wake outcome: a woken resident, or the fallthrough
/// error the caller answers (no saved session matched).
pub(super) enum WakeRoute {
    Woken(Arc<ResidentWorker>),
    Fallthrough(String),
}

pub(crate) const ROUTE_TIMEOUT_MS: u64 = 30_000;
pub(crate) const SUMMARY_TIMEOUT_MS: u64 = 5_000;
/// Overrides [`ROUTE_TIMEOUT_MS`] for control routes when set to a positive number of
/// milliseconds (tests of the stop escalation use this seam).
const ROUTE_TIMEOUT_ENV: &str = "BEEHIVE_DAEMON_ROUTE_TIMEOUT_MS";

/// The budget of a short control route: [`ROUTE_TIMEOUT_MS`] unless the env seam overrides it.
pub(crate) fn route_timeout_ms() -> u64 {
    std::env::var(ROUTE_TIMEOUT_ENV)
        .ok()
        .and_then(|raw| raw.trim().parse::<u64>().ok())
        .filter(|ms| *ms > 0)
        .unwrap_or(ROUTE_TIMEOUT_MS)
}
/// The route failure for a worker whose command channel is gone: the request did not
/// leave the supervisor, so the route may retry it without risking a duplicate landing.
pub(crate) const WORKER_NOT_CONNECTED: &str = "Session worker is not connected";

/// How a route to a worker failed. The `Display` text is what clients see, so
/// callers branch on the variant (via [`Self::of`]), never on the text.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum WorkerRouteError {
    /// [`WORKER_NOT_CONNECTED`]: the request never left the supervisor.
    NotConnected,
    TimedOut,
    /// TS daemon-worker-client.ts:98 reports this when the worker socket closes.
    SocketClosed,
}

impl WorkerRouteError {
    /// The route failure an error carries anywhere in its context chain.
    pub(crate) fn of(error: &anyhow::Error) -> Option<Self> {
        error.downcast_ref::<Self>().copied()
    }
}

impl std::fmt::Display for WorkerRouteError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(match self {
            Self::NotConnected => WORKER_NOT_CONNECTED,
            Self::TimedOut => "Session worker timed out",
            Self::SocketClosed => "Daemon worker socket closed",
        })
    }
}

impl std::error::Error for WorkerRouteError {}

/// Resolve a pending request whose frame provably never reached the worker with the
/// retryable not-connected failure, never an ambiguous timeout.
pub(super) async fn fail_unsent_request(resident: &Arc<ResidentWorker>, request_id: &str) {
    if let Some(reply) = resident.pending.lock().await.remove(request_id) {
        let _ = reply.send(WorkerReply::Typed(response_failure(
            Some(request_id),
            "route",
            WORKER_NOT_CONNECTED,
            None,
        )));
    }
}
/// TS daemon-supervisor.ts:204 `WORKER_REQUEST_TIMEOUT_MS`.
pub(crate) const WORKER_REQUEST_TIMEOUT_MS: u64 = 24 * 60 * 60 * 1000;

/// The route budget of a client command: turn-long waits ride TS's 24 h
/// worker-request budget; everything else is a short control route.
pub(crate) fn client_route_timeout(command: &DaemonCommand) -> u64 {
    if matches!(
        command,
        DaemonCommand::PromptAndWait { .. }
            | DaemonCommand::WaitForIdle { .. }
            // Headless completion settles a whole autonomous run.
            | DaemonCommand::WaitForHeadlessCompletion { .. }
            // Compaction runs a summarizer model call, like a turn.
            | DaemonCommand::Compact { .. }
            // A tree navigation may run a branch-summary model call.
            | DaemonCommand::NavigateTree { .. }
    ) {
        WORKER_REQUEST_TIMEOUT_MS
    } else {
        route_timeout_ms()
    }
}

impl Supervisor {
    pub(crate) async fn route_command(
        &self,
        resident: &Arc<ResidentWorker>,
        command_type: &str,
        payload: Value,
        timeout_ms: u64,
        admission: RouteAdmission,
    ) -> Result<WorkerReply> {
        let cmd_tx = {
            let guard = resident.cmd_tx.lock().await;
            guard
                .clone()
                .ok_or_else(|| anyhow::Error::new(WorkerRouteError::NotConnected))?
        };
        self.route_command_on(
            resident,
            cmd_tx,
            command_type,
            payload,
            timeout_ms,
            admission,
        )
        .await
    }

    /// Route over an explicit worker channel: the handshake's own private one, or the
    /// resident's installed channel via [`Self::route_command`] — only the channel differs.
    pub(crate) async fn route_command_on(
        &self,
        resident: &Arc<ResidentWorker>,
        cmd_tx: mpsc::Sender<WorkerRequest>,
        command_type: &str,
        payload: Value,
        timeout_ms: u64,
        admission: RouteAdmission,
    ) -> Result<WorkerReply> {
        // Bounded admission: a client request answers the overload refusal when the bound is
        // full; internal traffic waits for a slot inside the budget.
        let deadline = tokio::time::Instant::now() + Duration::from_millis(timeout_ms);
        // The semaphore methods take their Arc by value (the permit owns it for its
        // lifetime), so the route hands them a strong reference of their own.
        let inflight = Arc::clone(&resident.inflight);
        let _permit = match admission {
            RouteAdmission::ClientRequest => match inflight.try_acquire_owned() {
                Ok(permit) => permit,
                Err(_saturated) => {
                    self.note_daemon_event("worker_overloaded", None);
                    return Ok(WorkerReply::Typed(
                        crate::backpressure::overloaded_response(command_type, &resident.worker_id),
                    ));
                }
            },
            RouteAdmission::SupervisorInternal => {
                match tokio::time::timeout_at(deadline, inflight.acquire_owned()).await {
                    Ok(Ok(permit)) => permit,
                    // Both remaining shapes are budget exhaustion: the wait elapsed, or the
                    // semaphore closed with its resident.
                    Ok(Err(_)) | Err(_) => {
                        return Err(anyhow::Error::new(WorkerRouteError::TimedOut))
                    }
                }
            }
        };
        // A retired worker admits no client request (the
        // retire-then-release order of the idle passivation fence): the
        // check runs after admission, so a route that passed readiness
        // before the retire cannot enqueue behind it.
        if matches!(admission, RouteAdmission::ClientRequest) && resident.route_state().retired() {
            return Err(anyhow::Error::new(WorkerRouteError::NotConnected));
        }
        let (reply_tx, reply_rx) = oneshot::channel();
        let request_id = uuid::Uuid::new_v4().to_string();
        resident
            .pending
            .lock()
            .await
            .insert(request_id.clone(), reply_tx);
        // A full channel means the writer pump is wedged: client commands answer the same
        // overload refusal (a cancelled send enqueues nothing, so a retry cannot duplicate).
        let request = WorkerRequest {
            request_id: request_id.clone(),
            command_type: command_type.to_string(),
            payload,
        };
        let unsent = match cmd_tx.try_send(request) {
            Ok(()) => None,
            Err(mpsc::error::TrySendError::Full(unsent)) => Some(unsent),
            Err(mpsc::error::TrySendError::Closed(_)) => {
                resident.pending.lock().await.remove(&request_id);
                return Err(anyhow::Error::new(WorkerRouteError::NotConnected));
            }
        };
        if let Some(unsent) = unsent {
            match admission {
                RouteAdmission::ClientRequest => {
                    resident.pending.lock().await.remove(&request_id);
                    self.note_daemon_event("worker_overloaded", None);
                    return Ok(WorkerReply::Typed(
                        crate::backpressure::overloaded_response(command_type, &resident.worker_id),
                    ));
                }
                RouteAdmission::SupervisorInternal => {
                    match tokio::time::timeout_at(deadline, cmd_tx.send(unsent)).await {
                        Ok(Ok(())) => {}
                        Ok(Err(_channel_closed)) => {
                            resident.pending.lock().await.remove(&request_id);
                            return Err(anyhow::Error::new(WorkerRouteError::NotConnected));
                        }
                        Err(_budget_elapsed) => {
                            resident.pending.lock().await.remove(&request_id);
                            return Err(anyhow::Error::new(WorkerRouteError::TimedOut));
                        }
                    }
                }
            }
        }
        match tokio::time::timeout_at(deadline, reply_rx).await {
            // The writer pump resolves provably-unsent requests with the not-connected
            // failure: surface it as the retryable route error, not a worker response.
            Ok(Ok(WorkerReply::Typed(response)))
                if !response.success && response.error.as_deref() == Some(WORKER_NOT_CONNECTED) =>
            {
                Err(anyhow::Error::new(WorkerRouteError::NotConnected))
            }
            Ok(Ok(reply)) => Ok(reply),
            Ok(Err(_)) => Err(anyhow::Error::new(WorkerRouteError::SocketClosed)),
            Err(_) => {
                // A timed-out request's reply slot must not sit in the pending map forever
                // (a wedged worker never answers).
                resident.pending.lock().await.remove(&request_id);
                Err(anyhow::Error::new(WorkerRouteError::TimedOut))
            }
        }
    }

    /// Route one client-facing command, waiting out an in-flight worker replacement inside
    /// the budget; only the not-connected error is retried (never duplicates a command).
    pub(crate) async fn route_command_ready(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        command_type: &str,
        payload: Value,
        timeout_ms: u64,
        admission: RouteAdmission,
    ) -> Result<WorkerReply> {
        let deadline = tokio::time::Instant::now() + Duration::from_millis(timeout_ms);
        loop {
            self.await_route_ready(resident, deadline).await?;
            let remaining_ms = deadline
                .saturating_duration_since(tokio::time::Instant::now())
                .as_millis() as u64;
            match self
                .route_command(
                    resident,
                    command_type,
                    payload.clone(),
                    remaining_ms,
                    admission,
                )
                .await
            {
                // The socket died before the send: the command never reached a worker, so
                // waiting for the replacement and sending again cannot duplicate it.
                Err(error)
                    if WorkerRouteError::of(&error) == Some(WorkerRouteError::NotConnected) =>
                {
                    if tokio::time::Instant::now() >= deadline
                        || resident.route_state().retired()
                        || self.is_stopping(resident)
                    {
                        return Err(error);
                    }
                }
                other => return other,
            }
        }
    }

    /// The typed [`Self::route_command`]: supervisor-internal forwards read the
    /// response tree, so the relayed byte path parses back here.
    pub(crate) async fn route_command_typed(
        &self,
        resident: &Arc<ResidentWorker>,
        command_type: &str,
        payload: Value,
        timeout_ms: u64,
        admission: RouteAdmission,
    ) -> Result<DaemonResponse> {
        self.route_command(resident, command_type, payload, timeout_ms, admission)
            .await?
            .typed()
    }

    /// The typed [`Self::route_command_on`]: the handshake's private-channel route.
    pub(crate) async fn route_command_on_typed(
        &self,
        resident: &Arc<ResidentWorker>,
        cmd_tx: mpsc::Sender<WorkerRequest>,
        command_type: &str,
        payload: Value,
        timeout_ms: u64,
        admission: RouteAdmission,
    ) -> Result<DaemonResponse> {
        self.route_command_on(
            resident,
            cmd_tx,
            command_type,
            payload,
            timeout_ms,
            admission,
        )
        .await?
        .typed()
    }

    /// The typed [`Self::route_command_ready`].
    pub(crate) async fn route_command_ready_typed(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        command_type: &str,
        payload: Value,
        timeout_ms: u64,
        admission: RouteAdmission,
    ) -> Result<DaemonResponse> {
        self.route_command_ready(resident, command_type, payload, timeout_ms, admission)
            .await?
            .typed()
    }

    /// Wait until the resident is route-ready (a live connection whose session
    /// create completed), bailing fast on retired/stopping workers.
    async fn await_route_ready(
        &self,
        resident: &Arc<ResidentWorker>,
        deadline: tokio::time::Instant,
    ) -> Result<()> {
        let mut state = resident.route_state_watcher();
        loop {
            let current = *state.borrow_and_update();
            if current.connected && current.session_ready {
                return Ok(());
            }
            if current.retired() || self.is_stopping(resident) {
                return Err(anyhow::Error::new(WorkerRouteError::NotConnected));
            }
            let now = tokio::time::Instant::now();
            if now >= deadline {
                return Err(anyhow::Error::new(WorkerRouteError::TimedOut));
            }
            // Sleep until the route state moves or the deadline passes.
            match tokio::time::timeout_at(deadline, state.changed()).await {
                Ok(Ok(())) => {}
                // The resident (and its watch sender) was dropped entirely.
                Ok(Err(_)) => return Err(anyhow::Error::new(WorkerRouteError::NotConnected)),
                Err(_) => return Err(anyhow::Error::new(WorkerRouteError::TimedOut)),
            }
        }
    }

    /// The saved-session wake for a passivated session (TS's tier-2 relaunch); a selector
    /// that resolves to no saved session falls through to the unknown-session error.
    pub(super) async fn wake_saved_session(self: &Arc<Self>, selector: &str) -> WakeRoute {
        let resolve_error = anyhow!(crate::protocol::unknown_active_session(selector));
        match self.wake_saved_target(&resolve_error, selector, None).await {
            crate::messaging::WakeOutcome::Woken(resident) => WakeRoute::Woken(resident),
            crate::messaging::WakeOutcome::Unknown => {
                // The routing selector is the session's ACTIVE id (the registry key), which
                // the catalog and ledger edges do not carry — the ROSTER row does.
                match self.wake_roster_session(selector).await {
                    Some(crate::messaging::WakeOutcome::Woken(resident)) => {
                        WakeRoute::Woken(resident)
                    }
                    Some(crate::messaging::WakeOutcome::Failed(message)) => {
                        WakeRoute::Fallthrough(message)
                    }
                    Some(crate::messaging::WakeOutcome::Unknown) | None => {
                        WakeRoute::Fallthrough(crate::protocol::unknown_active_session(selector))
                    }
                }
            }
            crate::messaging::WakeOutcome::Failed(message) => WakeRoute::Fallthrough(message),
        }
        // The command itself is untouched: the caller rebinds and routes it to the
        // woken resident (the prompt lands as the next turn on the replayed file).
    }

    /// The roster-row wake: a passive (or live-but-unregistered) row carrying
    /// this active session id names the session file to launch a worker over.
    async fn wake_roster_session(
        self: &Arc<Self>,
        selector: &str,
    ) -> Option<crate::messaging::WakeOutcome> {
        let mut files: Vec<String> = {
            let roster = self.roster.lock().unwrap();
            roster
                .by_active_session_id(selector)
                .map(|row| {
                    row.summary
                        .get("sessionFile")
                        .and_then(Value::as_str)
                        .map(str::to_string)
                })
                .into_iter()
                .flatten()
                .collect()
        };
        files.sort();
        files.dedup();
        let session_file = files.first()?.clone();
        // The passive row's durable summary carries the child identity; a revived child must
        // re-register as its parent's RLM child (`kind: subagent`), not as a top-level session.
        let (depth, runtime_metadata) = {
            let roster = self.roster.lock().unwrap();
            roster
                .by_active_session_id(selector)
                .map_or((0, json!({})), |row| {
                    let depth = row.summary.get("rlmDepth").and_then(Value::as_u64);
                    (
                        depth.unwrap_or_default(),
                        revived_runtime_metadata(&row.summary),
                    )
                })
        };
        let cwd = crate::session_store::read_session_info(std::path::Path::new(&session_file))
            .map_or_else(|| "/".to_string(), |info| info.cwd);
        // The identity rides `config.rlmDepth` + `runtime_metadata.rlmChildId` —
        // the keys launch_worker copies into the DURABLE create command's rest.
        let create = DaemonCommand::Create {
            id: None,
            session_path: Some(session_file.clone()),
            continue_recent: Some(false),
            no_session: None,
            name: None,
            config: Some(json!({ "cwd": cwd, "rlmDepth": depth })),
            telemetry_disabled: None,
            runtime_metadata: Some(runtime_metadata),
            lifecycle: None,
            env: None,
            launch_env: None,
            rest: serde_json::Map::default(),
        };
        // Reuse before launching (TS `createOrReuseWorker`): a concurrent revival
        // may already host the file.
        if let Some(resident) = self.registry.find_by_session_file(&session_file).await {
            return Some(crate::messaging::WakeOutcome::Woken(resident));
        }
        // The caller's route budget bounds the WAIT, not the launch: the launch detaches and
        // runs to completion; a timeout tries the join lookup first.
        let launch = tokio::spawn({
            let supervisor = Arc::clone(self);
            let create = create;
            async move {
                supervisor
                    .launch_worker(&create, None, RosterFamilySeedOwner::Registration)
                    .await
            }
        });
        let launched =
            tokio::time::timeout(std::time::Duration::from_millis(ROUTE_TIMEOUT_MS), launch).await;
        match launched {
            Ok(Ok(Ok((resident, _create_summary)))) => {
                self.refresh_roster_entry(&resident).await;
                Some(crate::messaging::WakeOutcome::Woken(resident))
            }
            Ok(Ok(Err(error))) => {
                // The check-and-launch race: the rival wins the session lease while this launch
                // runs, so the loser joins the rival's resident instead of failing its command.
                if let Some(resident) = self.registry.find_by_session_file(&session_file).await {
                    return Some(crate::messaging::WakeOutcome::Woken(resident));
                }
                Some(crate::messaging::WakeOutcome::Failed(format!("{error:#}")))
            }
            Ok(Err(join_error)) => Some(crate::messaging::WakeOutcome::Failed(format!(
                "the revival launch task: {join_error}"
            ))),
            Err(_budget) => {
                if let Some(resident) = self.registry.find_by_session_file(&session_file).await {
                    return Some(crate::messaging::WakeOutcome::Woken(resident));
                }
                Some(crate::messaging::WakeOutcome::Failed(
                    "the revival launch exceeded the route budget; retry the command".to_string(),
                ))
            }
        }
    }

    /// The ledger tombstone for a delete aimed at a STOPPED child: no worker to kill, the
    /// tombstone IS the deletion boundary, persisted before any teardown.
    pub(super) async fn tombstone_saved_rlm_child(
        self: &Arc<Self>,
        selector: &str,
        child_id: Option<&str>,
        reason: crate::rlm_ledger::RlmLedgerDeleteReason,
    ) -> anyhow::Result<()> {
        let ledger = self
            .rlm_spawn_ledger_for(None)
            .await
            .with_context(|| "resolve the spawn ledger sessions dir".to_string())?;
        // The child's identity: the explicit id the parent's delete carries, else
        // the live ledger edge matching the selector.
        let edges = ledger
            .live_edges()
            .with_context(|| "read the spawn ledger edges".to_string())?;
        let (child_id, session_file) = if let Some(resolved) =
            resolve_ledger_child(&edges, selector, child_id)
        {
            ledger
                .append_delete(&resolved.0, &resolved.1, reason)
                .with_context(|| format!("tombstone RLM subagent {}", resolved.0))?;
            resolved
        } else {
            // A retry after the boundary already stands: an earlier attempt tombstoned the
            // edge and ran its finalize, so only a still-running worker blocks the delete.
            let tombstoned: Vec<_> = ledger
                .edges(true)
                .with_context(|| "read the spawn ledger edges".to_string())?
                .into_iter()
                .filter(|edge| edge.deleted.is_some())
                .collect();
            let Some((deleted_child_id, session_file)) =
                resolve_ledger_child(&tombstoned, selector, child_id)
            else {
                anyhow::bail!("stopped RLM subagent \"{selector}\" is not in the spawn ledger");
            };
            let canonical =
                crate::lease::canonical_session_path(std::path::Path::new(&session_file));
            for (_, descriptor) in
                crate::descriptor::load_descriptors(&self.descriptor_dir, &self.options.socket_path)
            {
                let same_session = descriptor.session_file.as_deref().is_some_and(|file| {
                    crate::lease::canonical_session_path(std::path::Path::new(file)) == canonical
                });
                if same_session
                    && !super::worker_lifecycle::worker_process_gone(
                        descriptor.pid,
                        descriptor.process_start_id.clone(),
                    )
                    .await
                {
                    anyhow::bail!(
                        "deleted RLM subagent \"{selector}\": worker {} (pid {}) is still running; delete refused until it exits",
                        descriptor.worker_id,
                        descriptor.pid
                    );
                }
            }
            // The first attempt may have stopped after appending its tombstone.
            // Reuse the same finalization without writing a second boundary.
            (deleted_child_id, session_file)
        };
        // The stopped child's teardown mirrors the resident delete's end state: the usage
        // capture, archived state, and artifact sweep land as a live child's kill leaves them.
        // Live coverage captured AFTER the tombstone append: a wake that registered a resident
        // between the two must be visible here (the archive/sweep skips its tree).
        let live = self.live_session_files().await;
        if self
            .registry
            .find_by_session_file(&session_file)
            .await
            .is_some()
        {
            // A revival raced the delete: the tombstone stands as the durable boundary, but the
            // revived session stays live — no archive, no artifact sweep.
            return Ok(());
        }
        crate::stop_cleanup::finalize_archived_stop(
            &ledger,
            std::path::Path::new(&session_file),
            &live,
        );
        self.capture_deleted_child_usage(&session_file, &child_id, "rlm_delete")
            .await;
        crate::saved_session_commands::remove_session_artifacts(std::path::Path::new(
            &session_file,
        ));
        // The resident delete's end state, continued: no stop ran for
        // this child (its worker was already passivated), so the
        // passivation's row lingers unowned while the bucket bills the
        // captured spend on the parent - the same settle the resident
        // delete's pass performs, in one push.
        let changed = self.refresh_deleted_descendant_usage().await;
        let canonical = crate::lease::canonical_session_path(std::path::Path::new(&session_file))
            .to_string_lossy()
            .to_string();
        let removed: Vec<String> = {
            let mut roster = self.roster.lock().unwrap();
            let agent_id = roster
                .by_session_file(&canonical)
                .map(|row| row.agent_id.clone());
            if let Some(agent_id) = &agent_id {
                roster.delete(agent_id);
            }
            agent_id.into_iter().collect()
        };
        self.push_roster_update(changed, removed);
        Ok(())
    }
}

/// `get_session_messages` over a session file no worker holds; the file I/O runs off
/// the async runtime.
pub(super) async fn saved_session_messages(
    session_file: &str,
    start: i64,
    limit: u64,
    roles: &[String],
) -> Result<Value> {
    let query = crate::session_store::SessionMessagesQuery::new(start, limit, roles)?;
    let path = std::path::PathBuf::from(session_file);
    let slice = tokio::task::spawn_blocking(move || query.read_file(&path)).await??;
    Ok(slice.into_reply())
}

/// The ledger edge a delete addresses, as `(child_id, child_file)`. `rlmChildId` is the durable
/// key; the selector is the child's LIVE id, NOT the file stem. Order: (1a) edge matching BOTH
/// the stem and the id; (1b) the LAST edge carrying the id; (2) the stem-matching edge.
fn resolve_ledger_child(
    edges: &[crate::rlm_ledger::RlmLedgerEdge],
    selector: &str,
    child_id: Option<&str>,
) -> Option<(String, String)> {
    let stem_matches = |edge: &crate::rlm_ledger::RlmLedgerEdge| {
        std::path::Path::new(&edge.child)
            .file_stem()
            .is_some_and(|name| name.to_string_lossy() == selector)
    };
    let found = match child_id {
        Some(id) => edges
            .iter()
            .find(|edge| stem_matches(edge) && edge.child_id == id)
            .or_else(|| edges.iter().rev().find(|edge| edge.child_id == id)),
        None => edges.iter().find(|edge| stem_matches(edge)),
    };
    found.map(|edge| (edge.child_id.clone(), edge.child.clone()))
}

/// The client response line for one relayed worker payload: the worker's
/// own `response_line` bytes with the client's command id spliced in front.
pub(crate) fn spliced_client_line(command_id: &str, worker_payload: &[u8]) -> Vec<u8> {
    let mut line = Vec::with_capacity(command_id.len() + worker_payload.len() + 8);
    line.extend_from_slice(b"{\"id\":");
    serde_json::to_writer(&mut line, &Value::String(command_id.to_string()))
        .expect("a command id serializes");
    line.extend_from_slice(b",");
    if worker_payload.first() == Some(&b'{') {
        line.extend_from_slice(&worker_payload[1..]);
    } else {
        line.extend_from_slice(worker_payload);
    }
    line.push(b'\n');
    line
}

/// The create `runtimeMetadata` that re-registers a revived RLM child under its parent: without
/// `kind: subagent` the worker comes back as a top-level session and the roster lists it twice.
fn revived_runtime_metadata(summary: &Value) -> Value {
    let text = |key: &str| summary.get(key).and_then(Value::as_str);
    let Some(child_id) = text("rlmChildId").filter(|id| !id.is_empty()) else {
        return json!({});
    };
    let mut metadata = json!({ "kind": "subagent", "rlmChildId": child_id });
    for key in ["parentSessionId", "parentActiveSessionId"] {
        if let Some(value) = text(key) {
            metadata[key] = json!(value);
        }
    }
    metadata
}

#[cfg(test)]
mod revived_metadata_tests {
    use super::*;

    #[test]
    fn a_passive_child_row_revives_as_that_parents_subagent() {
        let row = json!({
            "rlmChildId": "sub-1",
            "parentSessionId": "p1",
            "runtimeKind": "subagent",
            "rlmDepth": 1,
        });
        assert_eq!(
            revived_runtime_metadata(&row),
            json!({ "kind": "subagent", "rlmChildId": "sub-1", "parentSessionId": "p1" })
        );
        assert_eq!(
            revived_runtime_metadata(&json!({ "rlmDepth": 0 })),
            json!({})
        );
    }
}
