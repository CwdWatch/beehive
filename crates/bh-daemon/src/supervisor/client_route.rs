//! The client-command route: resolve the addressed session (stale-id rebind,
//! saved-session wake, delete of a stopped child), run a kill's durable
//! pre-route steps, forward to the worker, and answer the client (a raw byte
//! splice when the supervisor edits nothing, the typed response otherwise).
use super::routing::{
    client_route_timeout, saved_session_messages, spliced_client_line, WakeRoute,
};
use super::{
    anyhow, attach_client_capabilities, client_command_payload, command_active_session_id, json,
    response_failure, response_line, response_success, streamed_attach_lines, wants_chunked, Arc,
    DaemonCommand, Outbound, ResidentWorker, RouteAdmission, SnapshotPurpose, Supervisor, Value,
    WorkerReply,
};

/// The frames to write to the client and whether the connection then closes.
pub(crate) type ClientLines = (Vec<Value>, bool);

/// One client command being routed, with the ids its answer echoes.
struct ClientRoute<'a> {
    command: &'a DaemonCommand,
    command_id: String,
    type_name: String,
}

impl ClientRoute<'_> {
    fn failure(&self, message: &str) -> ClientLines {
        (
            vec![response_line(&response_failure(
                Some(&self.command_id),
                &self.type_name,
                message,
                None,
            ))],
            false,
        )
    }

    fn success(&self) -> ClientLines {
        (
            vec![response_line(&response_success(
                Some(&self.command_id),
                &self.type_name,
                None,
            ))],
            false,
        )
    }

    /// The `rlmLedgerDelete` reason and child id a `Kill` carries when it
    /// deletes a subagent.
    fn ledger_delete(&self) -> Option<(crate::rlm_ledger::RlmLedgerDeleteReason, Option<String>)> {
        let DaemonCommand::Kill { rest, .. } = self.command else {
            return None;
        };
        let reason = rest
            .get("rlmLedgerDelete")
            .and_then(Value::as_str)
            .and_then(crate::rlm_ledger::RlmLedgerDeleteReason::from_wire)?;
        let child_id = rest
            .get("rlmChildId")
            .and_then(Value::as_str)
            .map(str::to_string);
        Some((reason, child_id))
    }

    fn attach_event(&self) -> &'static str {
        if matches!(self.command, DaemonCommand::Reattach { .. }) {
            "reattach"
        } else {
            "attach"
        }
    }
}

impl Supervisor {
    pub(crate) async fn route_client_command(
        self: &Arc<Self>,
        command: &DaemonCommand,
        client_id: &str,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
        command_id: String,
        type_name: String,
        // The connection's raw outbound queue when the caller is the connection dispatch
        // itself; `None` (supervisor-internal callers) forces the typed path.
        raw_out: Option<&tokio::sync::mpsc::Sender<(Vec<Outbound>, bool)>>,
    ) -> ClientLines {
        let route = ClientRoute {
            command,
            command_id,
            type_name,
        };
        // Routing gate: the generic forward requires the `activeSessionId` field
        // (present-but-empty is an unknown session).
        let Some(selector) = command_active_session_id(command) else {
            return route.failure(&format!(
                "Supervisor cannot route daemon command: {}",
                route.type_name
            ));
        };
        let (resident, rebound_to) =
            match self.resolve_route_target(&route, selector, attached).await {
                Ok(target) => target,
                Err(answer) => return answer,
            };
        let plain_kill = match self.run_kill_pre_route(&route, &resident).await {
            Ok(plain_kill) => plain_kill,
            Err(answer) => return answer,
        };
        if let DaemonCommand::Attach {
            telemetry_disabled: Some(true),
            ..
        }
        | DaemonCommand::Reattach {
            telemetry_disabled: Some(true),
            ..
        } = command
        {
            let worker_disabled = {
                let descriptor = resident.descriptor.lock().await;
                descriptor.telemetry_disabled
            };
            if worker_disabled != Some(true) {
                // A telemetry-disabled client may not attach to a worker with telemetry enabled.
                return route.failure("Cannot attach to this active agent while telemetry is disabled for the current invocation. Stop the agent and retry so it can restart without telemetry.");
            }
        }
        let (mut worker_command, mut payload) = match client_command_payload(command, client_id) {
            Ok(payload) => payload,
            Err(error) => return route.failure(&error.to_string()),
        };
        // A rebind retargets the routed frame (the worker does not know the
        // superseded id); a rebound reattach routes as the worker's attach.
        if let Some(current) = &rebound_to {
            if let Some(object) = payload.as_object_mut() {
                object.insert("activeSessionId".to_string(), json!(current));
            }
            if worker_command == "reattach" {
                worker_command = "attach";
            }
        }
        let response = self
            .forward_to_worker(&route, &resident, worker_command, payload)
            .await;
        let rebound = rebound_to.is_some();
        if raw_out.is_some()
            && response
                .as_ref()
                .is_ok_and(|reply| spliceable(command, reply, rebound))
        {
            if let (Ok(reply), Some(raw_out)) = (response.as_ref(), raw_out) {
                self.relay_spliced(&route, &resident, attached, reply, raw_out)
                    .await;
            }
            return (Vec::new(), false);
        }
        match response {
            Ok(reply) => {
                self.answer_typed(&route, &resident, attached, rebound, plain_kill, reply)
                    .await
            }
            Err(error) => {
                // TS's root-kill `finally` runs its stop on a thrown forward as well, so the
                // lease cannot outlive the command; child closes keep the plain forward.
                if plain_kill {
                    if let DaemonCommand::Kill { rest, .. } = command {
                        self.finish_plain_kill_stop(&resident, rest).await;
                    }
                }
                route.failure(&error.to_string())
            }
        }
    }

    /// The worker the command addresses and, when the selector named a
    /// superseded id, the current id the routed command is rewritten to. An
    /// `Err` is the answer for a command that never reaches a worker.
    async fn resolve_route_target(
        self: &Arc<Self>,
        route: &ClientRoute<'_>,
        selector: &str,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
    ) -> Result<(Arc<ResidentWorker>, Option<String>), ClientLines> {
        if let Ok(resident) = self.registry.resolve(selector).await {
            return Ok((resident, None));
        }
        let command = route.command;
        // The stale-active-id rebind: the command never reached a worker, so
        // routing once to the current resident delivers it exactly once.
        if let Some(resident) = self.binding_target(selector).await {
            // A detach addressed to a superseded id has no worker to reach:
            // forwarding it would drop the client's fresh attach, so retire
            // the stale address here.
            if matches!(command, DaemonCommand::Detach { .. }) {
                attached.detach(&self.session_subscribers, selector);
                return Err(route.success());
            }
            let rebound = self.rebind_connection(selector, &resident, attached).await;
            return Ok((resident, Some(rebound)));
        }
        // The passivated-session surfaces (TS's whole-worker idle eviction: the
        // worker is gone, the session file survives). A prompt-family command
        // (or an attach) aimed at a session whose worker stopped resolves the
        // SAVED session and wakes it (reuse a resident host, otherwise launch
        // a fresh worker over the file — TS's tier-2 relaunch); a delete's kill
        // marker resolves the ledger edge and tombstones without a worker. A
        // parent-directed rename must hydrate its target the same way (TS
        // `renameAgentFamilySession` resolves through the hydrated target).
        if matches!(
            command,
            DaemonCommand::Prompt { .. }
                | DaemonCommand::PromptAndWait { .. }
                | DaemonCommand::Steer { .. }
                | DaemonCommand::FollowUp { .. }
                | DaemonCommand::Attach { .. }
                | DaemonCommand::Reattach { .. }
                | DaemonCommand::Rename { .. }
                | DaemonCommand::WaitForIdle { .. }
        ) {
            return match self.wake_saved_session(selector).await {
                WakeRoute::Woken(resident) => {
                    let rebound = self.rebind_connection(selector, &resident, attached).await;
                    Ok((resident, Some(rebound)))
                }
                WakeRoute::Fallthrough(message) => Err(route.failure(&message)),
            };
        }
        if let DaemonCommand::GetSessionMessages {
            start,
            limit,
            roles,
            session_file: Some(session_file),
            ..
        } = command
        {
            // A family member's read of a session no worker holds (a
            // passivated child): a read-only open of its file, never a wake.
            let response = match saved_session_messages(session_file, *start, *limit, roles).await {
                Ok(data) => response_success(Some(&route.command_id), &route.type_name, Some(data)),
                Err(error) => response_failure(
                    Some(&route.command_id),
                    &route.type_name,
                    &format!("{error:#}"),
                    None,
                ),
            };
            return Err((vec![response_line(&response)], false));
        }
        if let Some((reason, child_id)) = route.ledger_delete() {
            // The delete of a stopped child: no worker to kill — the ledger
            // tombstone IS the deletion boundary.
            return Err(
                match self
                    .tombstone_saved_rlm_child(selector, child_id.as_deref(), reason)
                    .await
                {
                    Ok(()) => route.success(),
                    Err(error) => {
                        route.failure(&format!("Failed to delete RLM subagent: {error:#}"))
                    }
                },
            );
        }
        // No delete marker: a kill of a stopped session stays the plain
        // unknown-session error — nothing to kill.
        Err(route.failure(&crate::protocol::unknown_active_session(selector)))
    }

    /// A kill's durable steps before the worker is told. Returns whether it
    /// is a plain (root) kill, whose stop must finish even if the forward
    /// fails; an `Err` is the answer when the kill is already settled or
    /// refused.
    async fn run_kill_pre_route(
        self: &Arc<Self>,
        route: &ClientRoute<'_>,
        resident: &Arc<ResidentWorker>,
    ) -> Result<bool, ClientLines> {
        let DaemonCommand::Kill { rest, .. } = route.command else {
            return Ok(false);
        };
        // The plain-kill gate (TS `isRootKill`): the `rlmCloseReason` marker is a child-close
        // cascade, not a root kill. Only the plain kill tombstones and finalizes BEFORE the
        // worker is told, so a mid-stop death adopts the tombstone.
        let target_depth = resident
            .descriptor
            .lock()
            .await
            .create_command
            .rest
            .get("rlmDepth")
            .and_then(Value::as_u64)
            .unwrap_or(0);
        let plain_kill = !rest.contains_key("rlmCloseReason") || target_depth == 0;
        if plain_kill {
            if let Err(error) = self.persist_stop_tombstone(resident).await {
                return Err(
                    route.failure(&format!("Failed to persist the session stop: {error:#}"))
                );
            }
        }
        // A delete's deletion boundary persists BEFORE the teardown: a failed tombstone is
        // a failed, retryable deletion; a plain stop must not tombstone the child.
        if let Some((reason, child_id)) = route.ledger_delete() {
            if let Err(error) = self
                .tombstone_rlm_child(resident, child_id.as_deref(), reason)
                .await
            {
                return Err(route.failure(&format!("Failed to delete RLM subagent: {error:#}")));
            }
            // A dead worker can never answer the kill: a routed kill would fail (not
            // connected) after the stop already ran. The tombstone stands, so the stop
            // completes without a handshake and the delete succeeds.
            let (pid, start_id) = {
                let descriptor = resident.descriptor.lock().await;
                (descriptor.pid, descriptor.process_start_id.clone())
            };
            if super::worker_lifecycle::worker_process_gone(pid, start_id).await {
                self.finish_plain_kill_stop(resident, rest).await;
                return Err(route.success());
            }
        }
        Ok(plain_kill)
    }

    /// Forward the command to the worker. `Kill` is the one client command
    /// with a durable pre-route side effect (its stop tombstone), so it rides
    /// the never-refused control admission.
    async fn forward_to_worker(
        self: &Arc<Self>,
        route: &ClientRoute<'_>,
        resident: &Arc<ResidentWorker>,
        worker_command: &str,
        payload: Value,
    ) -> anyhow::Result<WorkerReply> {
        let command = route.command;
        let timeout = client_route_timeout(command);
        let admission = match command {
            DaemonCommand::Kill { .. } => RouteAdmission::SupervisorInternal,
            _ => RouteAdmission::ClientRequest,
        };
        // TS daemon-supervisor's `routeClientCommand` wraps the live
        // `rename`/`set_session_name` forward in the name-reservation
        // ladder: name uniqueness is daemon-owned, so a session worker's
        // own rename can never mint a duplicate sibling name.
        match command {
            DaemonCommand::Rename { name, .. } | DaemonCommand::SetSessionName { name, .. } => {
                match self.live_session_name_scope(&resident.worker_id, name.trim().to_string()) {
                    Ok(scope) => self
                        .with_session_name_reservation(
                            &scope,
                            self.route_command_ready(
                                resident,
                                worker_command,
                                payload,
                                timeout,
                                admission,
                            ),
                        )
                        .await
                        .unwrap_or_else(|error| Err(anyhow!(error))),
                    Err(error) => Err(anyhow!(error)),
                }
            }
            _ => {
                self.route_command_ready(resident, worker_command, payload, timeout, admission)
                    .await
            }
        }
    }

    /// Record the binding table's view of an attach the worker answered: the
    /// id the worker reports (a durable-id or file-stem attach resolves to
    /// the worker's current id) becomes this client's attached id.
    async fn note_attached(
        self: &Arc<Self>,
        route: &ClientRoute<'_>,
        resident: &Arc<ResidentWorker>,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
        reported_id: Option<&str>,
    ) -> String {
        let active_id = reported_id.map_or_else(|| resident.worker_id.clone(), str::to_string);
        self.note_daemon_event(route.attach_event(), None);
        let (session_id, session_file) = {
            let descriptor = resident.descriptor.lock().await;
            (
                descriptor.root_session_id.clone(),
                descriptor.session_file.clone(),
            )
        };
        self.record_session_binding(&active_id, session_id.as_deref(), session_file.as_deref());
        attached.attach(&self.session_subscribers, &active_id);
        active_id
    }

    /// The byte relay: a routed response the supervisor neither edits nor
    /// inspects goes to the client as the worker's own payload bytes with the
    /// client's command id spliced in front.
    async fn relay_spliced(
        self: &Arc<Self>,
        route: &ClientRoute<'_>,
        resident: &Arc<ResidentWorker>,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
        reply: &WorkerReply,
        raw_out: &tokio::sync::mpsc::Sender<(Vec<Outbound>, bool)>,
    ) {
        let payload = reply.relayed_payload().unwrap_or_default();
        if reply.relayed_success() == Some(true)
            && matches!(
                route.command,
                DaemonCommand::Attach { .. } | DaemonCommand::Reattach { .. }
            )
        {
            self.note_attached(route, resident, attached, reply.relayed_active_session_id())
                .await;
        }
        let line = spliced_client_line(&route.command_id, payload);
        let _ = raw_out.send((vec![Outbound::Raw(line)], false)).await;
    }

    /// The typed answer: the worker's response stamped with the client's id,
    /// plus the supervisor bookkeeping its command owes (attach binding,
    /// detach, kill stop, subagent rename).
    async fn answer_typed(
        self: &Arc<Self>,
        route: &ClientRoute<'_>,
        resident: &Arc<ResidentWorker>,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
        rebound: bool,
        plain_kill: bool,
        reply: WorkerReply,
    ) -> ClientLines {
        let command = route.command;
        let mut response = reply.typed().unwrap_or_else(|_| {
            response_failure(
                Some(&route.command_id),
                &route.type_name,
                "invalid worker response",
                None,
            )
        });
        // Worker replies carry no client request id; clients match
        // responses by the id they sent, so stamp it back here.
        response.id = Some(route.command_id.clone());
        // A rebound reattach routed as the worker's attach still
        // answers as the command the client sent.
        if rebound && route.type_name == "reattach" {
            response.command.clone_from(&route.type_name);
        }
        if let DaemonCommand::Attach { capabilities, .. }
        | DaemonCommand::Reattach { capabilities, .. } = command
        {
            let reported_id = response
                .success
                .then_some(response.data.as_ref())
                .flatten()
                .map(|data| {
                    data.get("activeSessionId")
                        .and_then(Value::as_str)
                        .map(str::to_string)
                });
            if let Some(reported_id) = reported_id {
                let active_id = self
                    .note_attached(route, resident, attached, reported_id.as_deref())
                    .await;
                // The client's own capability set, not the supervisor's, is echoed in
                // the attach result.
                let client_capabilities = attach_client_capabilities(capabilities.as_deref());
                if let Some(client) = response
                    .data
                    .as_mut()
                    .and_then(|data| data.get_mut("client"))
                {
                    client["capabilities"] = json!(client_capabilities);
                }
                if wants_chunked(&client_capabilities) {
                    let purpose = if matches!(command, DaemonCommand::Reattach { .. }) {
                        SnapshotPurpose::Replacement
                    } else {
                        SnapshotPurpose::Attach
                    };
                    return streamed_attach_lines(response, &active_id, purpose);
                }
            }
            return (vec![response_line(&response)], false);
        }
        if let DaemonCommand::Detach { .. } = command {
            if response.success {
                self.note_daemon_event("detach", None);
                // The retire removes the RESIDENT's active id — the id the attached list
                // actually holds (the selector may be a durable-id alias). The registry
                // entry goes first: delivery stops at the detach instant.
                attached.detach(&self.session_subscribers, &resident.worker_id);
            }
        }
        if let DaemonCommand::Kill { rest, .. } = command {
            // TS's root-kill `finally`: the stop completes on a rejected or timed-out
            // forward too; the marker-carrying child closes keep the success gate.
            if plain_kill {
                self.finish_plain_kill_stop(resident, rest).await;
            } else if response.success {
                // A cascade-stop failure is observable (logged) instead of silently
                // skipping the retire/registry/passivation tail.
                if let Err(error) = self.stop_worker(resident).await {
                    self.log_line(&format!(
                        "session worker {} stop after kill failed: {error:#}; the tombstoned descriptor holds the stop for the next boot",
                        resident.worker_id
                    ));
                }
            }
        }
        if let DaemonCommand::Rename { name, .. } | DaemonCommand::SetSessionName { name, .. } =
            command
        {
            if response.success {
                self.record_subagent_rename(resident, name).await;
            }
        }
        (vec![response_line(&response)], false)
    }

    /// A subagent rename is durable in the ledger, so the passive roster
    /// keeps the new name after passivation. The TS worker appends it in
    /// `applyStateSessionName` for both commands; the Rust port keeps the one
    /// supervisor-side block.
    async fn record_subagent_rename(self: &Arc<Self>, resident: &Arc<ResidentWorker>, name: &str) {
        let (is_child, session_file) = {
            let descriptor = resident.descriptor.lock().await;
            (
                descriptor
                    .create_command
                    .rest
                    .get("rlmDepth")
                    .and_then(Value::as_u64)
                    .unwrap_or(0)
                    >= 1,
                descriptor.session_file.clone(),
            )
        };
        let (true, Some(session_file)) = (is_child, session_file) else {
            return;
        };
        if let Ok(ledger) = self.rlm_spawn_ledger_for(None).await {
            if let Err(error) = ledger.append_rename_by_child_path(&session_file, name) {
                self.log_line(&format!("failed to append RLM ledger rename: {error:#}"));
            }
        }
    }
}

/// Whether the worker's reply goes to the client as raw bytes. Only the
/// `response_line` shape splices: prepending the id reproduces the typed
/// path's key order exactly, without the parse, the per-key clone walk of
/// `from_value`, the `response_line` deep clone, and the re-serialize. The
/// typed path stays for every response the supervisor edits or reads beyond
/// the frame header's hints: chunked-snapshot attach clients, a rebound
/// reattach (command echo rewrite), and the small-payload bookkeeping
/// commands (detach, kill, rename, `set_session_name`, the promote-owned
/// catalog forms). An attach-family relay also needs the frame header's
/// success/activeSessionId hints for the supervisor's own bookkeeping; a
/// hint-less one falls back to the typed parse so the bookkeeping never
/// silently changes shape.
fn spliceable(command: &DaemonCommand, reply: &WorkerReply, rebound: bool) -> bool {
    let attach_family = matches!(
        command,
        DaemonCommand::Attach { .. } | DaemonCommand::Reattach { .. }
    );
    let client_wants_chunked = match command {
        DaemonCommand::Attach { capabilities, .. }
        | DaemonCommand::Reattach { capabilities, .. } => {
            wants_chunked(&attach_client_capabilities(capabilities.as_deref()))
        }
        _ => false,
    };
    let typed_needed = rebound
        || client_wants_chunked
        || matches!(
            command,
            DaemonCommand::Detach { .. }
                | DaemonCommand::Kill { .. }
                | DaemonCommand::Rename { .. }
                | DaemonCommand::SetSessionName { .. }
                | DaemonCommand::CronAdd {
                    promote_owned_session: Some(true),
                    ..
                }
                | DaemonCommand::HeartbeatSet {
                    promote_owned_session: Some(true),
                    ..
                }
        );
    let has_payload = reply
        .relayed_payload()
        .is_some_and(|payload| payload.starts_with(b"{\"type\":\"response\""));
    let hints_present = !attach_family
        || (reply.relayed_success().is_some() && reply.relayed_active_session_id().is_some());
    has_payload && hints_present && !typed_needed
}
