//! Client connections: the per-connection task - read loop, dispatch,
//! and the parsed-command execution surface.
use super::{
    app_version, broadcast, command_type_name, current_protocol_info,
    daemon_closing_shutdown_event, input_admission_id, json, parse_supervisor_command_line,
    response_failure, response_line, response_success, salvage_command_type, salvage_id,
    subscribers, util, Arc, AsyncBufReadExt, AsyncWriteExt, BufReader, ClientRouting,
    DaemonCommand, DaemonOutbound, DaemonRuntimeIdentity, Duration, EnvelopeParseError, Map,
    Ordering, Outbound, ResidentWorker, Result, RouteAdmission, Supervisor, TransportStream,
    TypedCreateRejection, Value, DAEMON_SCHEMA_ID, DAEMON_SCHEMA_REVISION, ROUTE_TIMEOUT_MS,
};

mod attach_commands;
mod daemon_commands;
mod live_session_commands;
mod saved_session_commands;
mod schedule_commands;
mod transport_commands;

/// The inputs of one parsed-command execution, handed from domain to domain.
struct CommandCtx<'a> {
    command: &'a DaemonCommand,
    effective_client_id: &'a Arc<std::sync::Mutex<String>>,
    request_client_id: &'a str,
    attached: &'a Arc<crate::supervisor::subscribers::ClientSubscriptions>,
    roster_subscribed: &'a Arc<std::sync::atomic::AtomicBool>,
    connection: &'a Arc<crate::input_pause_lease::ClientConnectionState>,
    connection_id: &'a str,
    command_id: String,
    type_name: String,
    stream: &'a tokio::sync::mpsc::Sender<(Vec<Outbound>, bool)>,
}

/// TS `OWNED_WORKER_DISCONNECT_GRACE_MS`: how long a client-owned worker
/// keeps running after its owner's last connection closes.
const OWNED_WORKER_DISCONNECT_GRACE: Duration = Duration::from_secs(30);

async fn write_line<W: AsyncWriteExt + Unpin>(writer: &mut W, value: &Value) -> Result<usize> {
    let mut line = serde_json::to_string(value)?;
    line.push('\n');
    let bytes = line.len();
    writer.write_all(line.as_bytes()).await?;
    writer.flush().await?;
    Ok(bytes)
}

/// Write one pre-serialized client line (the byte relay's raw form
/// already carries its trailing newline).
async fn write_raw_line<W: AsyncWriteExt + Unpin>(writer: &mut W, line: &[u8]) -> Result<usize> {
    let bytes = line.len();
    writer.write_all(line).await?;
    writer.flush().await?;
    Ok(bytes)
}

pub(crate) fn client_command_payload(
    command: &DaemonCommand,
    client_id: &str,
) -> Result<(&'static str, Value)> {
    let type_name = command_type_name(command);
    let mut payload = serde_json::to_value(command)?;
    if let Some(object) = payload.as_object_mut() {
        object.insert("clientId".to_string(), json!(client_id));
        // The supervisor always attaches slim; the client's OWN capability set rides
        // alongside as `clientCapabilities`, which the worker echoes into the attach result.
        if let DaemonCommand::Attach { capabilities, .. }
        | DaemonCommand::Reattach { capabilities, .. } = command
        {
            object.insert(
                "capabilities".to_string(),
                json!(["attach_snapshot", "event_sequence", "slim_attach"]),
            );
            object.insert(
                "clientCapabilities".to_string(),
                json!(crate::snapshot_stream::attach_client_capabilities(
                    capabilities.as_deref()
                )),
            );
        }
        // Create carries its fields under `config`; the worker reads them flat.
        if let Some(config) = object.remove("config") {
            if let Some(config) = config.as_object() {
                for (key, value) in config {
                    object.insert(key.clone(), value.clone());
                }
            }
        }
    }
    Ok((type_name, payload))
}

impl Supervisor {
    /// Register the connection, serve it, then deregister and arm the
    /// owner-disconnect cleanup (TS socket `cleanup`) on every exit path.
    pub(super) async fn handle_client(
        self: Arc<Self>,
        stream: Box<dyn TransportStream>,
    ) -> Result<()> {
        let connection_id = util::new_display_id();
        let effective_client_id = Arc::new(std::sync::Mutex::new(connection_id.clone()));
        self.client_connections
            .lock()
            .unwrap()
            .insert(connection_id.clone(), Arc::clone(&effective_client_id));
        let served = Arc::clone(&self)
            .serve_client(
                stream,
                connection_id.clone(),
                Arc::clone(&effective_client_id),
            )
            .await;
        self.client_connections
            .lock()
            .unwrap()
            .remove(&connection_id);
        let owner = effective_client_id.lock().unwrap().clone();
        self.schedule_owned_worker_cleanup_for_client(&owner).await;
        served
    }

    async fn serve_client(
        self: Arc<Self>,
        stream: Box<dyn TransportStream>,
        connection_id: String,
        effective_client_id: Arc<std::sync::Mutex<String>>,
    ) -> Result<()> {
        let (reader, mut writer) = stream.split();
        // The factory lane's advertisement gate reads the settings file
        // (metadata plus a locked read on a cache miss) — off the
        // executor thread, the same spawn_blocking posture as the daemon's
        // other settings reads. The read stays fresh per connection, so a
        // `/factory on` toggle surfaces on the next client start.
        let agent_dir = self.options.agent_dir.clone();
        let factory_capabilities = tokio::task::spawn_blocking(move || {
            crate::factory_activity::advertised_server_capabilities(&agent_dir)
        })
        .await
        .map_err(|error| anyhow::anyhow!("the factory settings read failed: {error:#}"))?;
        let hello = DaemonOutbound::DaemonHello {
            socket_path: self.options.socket_path.to_string_lossy().to_string(),
            protocol: current_protocol_info(),
            schema_id: Some(DAEMON_SCHEMA_ID.to_string()),
            schema_revision: Some(DAEMON_SCHEMA_REVISION),
            app_version: Some(app_version().to_string()),
            runtime: Some(DaemonRuntimeIdentity {
                build_id: concat!("bh-daemon-rs-", env!("CARGO_PKG_VERSION")).to_string(),
                executable_path: std::env::current_exe()
                    .map_or_default(|p| p.to_string_lossy().to_string()),
                entrypoint_path: None,
                launcher_path: None,
            }),
            supervisor_generation: Some(format!("sup:{}", std::process::id())),
            supervisor_pid: Some(u64::from(std::process::id())),
            supervisor_owner_token: Some(uuid::Uuid::new_v4().to_string()),
            supervisor_process_start_id: crate::protocol::process_start_id(std::process::id()),
            supervisor_socket_path: Some(self.options.socket_path.to_string_lossy().to_string()),
            client_id: connection_id.clone(),
            server_capabilities: factory_capabilities,
            rest: Map::default(),
        };
        write_line(&mut writer, &serde_json::to_value(&hello)?).await?;

        let mut reader = BufReader::new(reader);
        let mut line = String::new();
        let mut events = self.events.subscribe();
        // Session events ride this per-connection queue (the subscriber
        // registry resolves delivery at publish time, TS `handleWorkerFrame`
        // parity); broadcast-class events keep the ring above.
        let (targeted_tx, mut targeted_rx) = tokio::sync::mpsc::channel::<Arc<Value>>(
            crate::backpressure::TARGETED_EVENT_QUEUE_CAPACITY,
        );
        // Connection state shared with the per-command dispatch tasks (the registry
        // insertion is the delivery boundary).
        let attached = subscribers::ClientSubscriptions::new(connection_id.clone(), targeted_tx);
        // Roster subscription flag shared with the per-command dispatch
        // tasks (`roster_subscribe` flips it; the event arm filters pushes).
        let roster_subscribed: Arc<std::sync::atomic::AtomicBool> =
            Arc::new(std::sync::atomic::AtomicBool::new(false));
        let connection = Arc::new(crate::input_pause_lease::ClientConnectionState::new());
        // Completed dispatches flow back through this channel so the loop keeps
        // writing: a long command must not block this client's events or its other
        // commands. Bounded so a slow client stalls only its own dispatch tasks.
        let (dispatch_tx, mut dispatch_rx) = tokio::sync::mpsc::channel::<(Vec<Outbound>, bool)>(
            crate::backpressure::CLIENT_OUTBOUND_CAPACITY,
        );
        // One dispatch slot per concurrent command. The read arm is armed only while a
        // slot is free — at the bound the loop stops reading the client's socket
        // (transport-level flow control, not unbounded task spawn).
        let dispatch_slots = Arc::new(tokio::sync::Semaphore::new(
            crate::backpressure::CLIENT_DISPATCH_CONCURRENCY,
        ));
        // The loop yields the connection's result; a write failure parks the
        // error and falls through the shared exit tail below.
        let served: Result<()> = 'serve: loop {
            line.clear();
            tokio::select! {
                biased;
                read = reader.read_line(&mut line), if dispatch_slots.available_permits() > 0 => {
                    let Ok(read) = read else { break 'serve Ok(()) };
                    if read == 0 {
                        break 'serve Ok(());
                    }
                    let trimmed = line.trim().to_string();
                    if trimmed.is_empty() {
                        continue;
                    }
                    // The arm's guard proved a slot free (this loop is the only slot
                    // acquirer), so the non-blocking take always succeeds.
                    let dispatch_slot = Arc::clone(&dispatch_slots)
                        .try_acquire_owned()
                        .expect("the read arm's guard held a dispatch slot");
                    let supervisor = Arc::clone(&self);
                    let effective_client_id = Arc::clone(&effective_client_id);
                    let attached = Arc::clone(&attached);
                    let roster_subscribed = Arc::clone(&roster_subscribed);
                    let connection = Arc::clone(&connection);
                    let dispatch_tx = dispatch_tx.clone();
                    // A streaming command (list_saved_sessions) writes its progress frames
                    // through the SAME channel the response later takes, so they stay ordered.
                    let stream_tx = dispatch_tx.clone();
                    let connection_id = connection_id.clone();
                    tokio::spawn(async move {
                        let (lines, stop) = supervisor
                            .dispatch_client(
                                &trimmed,
                                &effective_client_id,
                                &attached,
                                &roster_subscribed,
                                &connection,
                                &connection_id,
                                &stream_tx,
                            )
                            .await;
                        if dispatch_tx.send((lines, stop)).await.is_err() && stop {
                            // Only a terminal shutdown owns the descriptor-deleting stop pass; an
                            // update restart must leave its descriptors for the successor.
                            supervisor
                                .start_shutdown_if_owner(&connection_id)
                                .await;
                        }
                        // The slot frees only once the bundle is in the queue.
                        drop(dispatch_slot);
                    });
                }
                targeted = targeted_rx.recv() => {
                    // A session event routed by the subscriber registry at
                    // publish time: the delivery decision already ran, the
                    // frame only writes (the queue preserves per-session
                    // publish order). The arm polls ahead of the response
                    // arm, so an event published before a response bundle
                    // is queued is written first - the worker's own
                    // event-before-response socket order survives the hop.
                    if let Some(payload) = targeted {
                        if let Err(error) = write_line(&mut writer, &payload).await {
                            // An event-write failure exits through the shared cleanup below.
                            break 'serve Err(error);
                        }
                    } else {
                        break 'serve Ok(());
                    }
                }
                dispatched = dispatch_rx.recv() => {
                    let Some((lines, stop)) = dispatched else { break 'serve Ok(()) };
                    for outbound in lines {
                        let written = match &outbound {
                            Outbound::Line(value) => write_line(&mut writer, value).await,
                            Outbound::Raw(line) => write_raw_line(&mut writer, line).await,
                        };
                        let bytes = match written {
                            Ok(bytes) => bytes,
                            Err(error) => {
                                // A failed response write must not strand the
                                // shutdown: the stop pass still has to run.
                                if stop {
                                    self.ensure_shutdown_started().await;
                                }
                                break 'serve Err(error);
                            }
                        };
                        // A large outbound response freed big transients: return the heap to
                        // the OS instead of letting the arenas hold the phase's peak.
                        drop(outbound);
                        bh_types::memory_release::trim_freed_heap_if_large(bytes);
                    }
                    if stop {
                        // The initiating client's response and daemon_closing lines are flushed
                        // above; only now may the stop pass end the runtime (the accept loop
                        // stays up until begin_shutdown sets accept_exit).
                        self.ensure_shutdown_started().await;
                        break 'serve Ok(());
                    }
                }
                event = events.recv() => {
                    match event {
                        Ok((routing, payload)) => {
                            let deliver = match &routing {
                                ClientRouting::Broadcast => true,
                                ClientRouting::BroadcastExcept {
                                    connection_id: excluded,
                                } => excluded.as_str() != connection_id.as_str(),
                                ClientRouting::RosterSubscribers => {
                                    roster_subscribed.load(std::sync::atomic::Ordering::SeqCst)
                                }
                            };
                            if deliver {
                                if let Err(error) = write_line(&mut writer, &payload).await {
                                    // An event-write failure exits through the shared cleanup below.
                                    break 'serve Err(error);
                                }
                            }
                        }
                        // A lagged receiver means the ring dropped this many events for THIS
                        // connection: the loss is the defined backpressure, but never invisible —
                        Err(broadcast::error::RecvError::Lagged(skipped)) => {
                            self.log_line(&format!(
                                "client {connection_id} lagged on the event ring: {skipped} events dropped"
                            ));
                        }
                        Err(broadcast::error::RecvError::Closed) => break 'serve Ok(()),
                    }
                }
            }
        };
        // Only the connection that accepted the shutdown may run the stop pass from this
        // fallback: another client disconnecting in the response window must not preempt the
        // acknowledgement. Every exit path lands here, including the write failures.
        self.retire_client_dispatches(&mut dispatch_rx, &connection_id)
            .await;
        // Detach from every attached session on disconnect (a TUI exit does not
        // stop the session). The registry entries go first — no session event may
        // be enqueued for a connection whose loop has exited.
        attached.detach_all(&self.session_subscribers);
        let attached_sessions = attached.session_ids();
        for active_session_id in &attached_sessions {
            if let Ok(resident) = self.registry.resolve(active_session_id).await {
                let payload = json!({ "type": "detach", "clientId": effective_client_id.lock().unwrap().clone() });
                let _ = self
                    .route_command_typed(
                        &resident,
                        "detach",
                        payload,
                        ROUTE_TIMEOUT_MS,
                        RouteAdmission::SupervisorInternal,
                    )
                    .await;
            }
        }
        // The disconnect's pause-lease cleanup: in-flight acquisitions invalidate, every held
        // lease releases, and waiting prompt admissions cancel with the TS cancellation error.
        self.release_all_client_pauses(&connection).await;
        connection.prompt_admissions.cancel_all_waiting();
        served
    }

    /// Retire a connection's response path before its asynchronous cleanup.
    async fn retire_client_dispatches(
        self: &Arc<Self>,
        dispatch_rx: &mut tokio::sync::mpsc::Receiver<(Vec<Outbound>, bool)>,
        connection_id: &str,
    ) {
        // Cleanup below awaits worker replies. A shutdown that claims this
        // connection later must fail its send and run the owner fallback,
        // rather than successfully enqueueing into a loop that has exited.
        dispatch_rx.close();
        self.start_shutdown_if_owner(connection_id).await;
    }

    /// The accepted-shutdown fallback on a connection's exit: only the
    /// connection that accepted the shutdown may start the stop pass, so
    /// another client disconnecting in the response window cannot preempt
    /// the acknowledgement.
    async fn start_shutdown_if_owner(self: &Arc<Self>, connection_id: &str) {
        let is_shutdown_owner =
            self.shutdown_owner.lock().unwrap().as_deref() == Some(connection_id);
        if is_shutdown_owner
            && self.shutting_down.load(Ordering::SeqCst)
            && !self.accept_exit.load(Ordering::SeqCst)
        {
            self.ensure_shutdown_started().await;
        }
    }

    /// Whether any live connection still speaks for `client_id` (one
    /// process may hold several connections).
    fn client_connected(&self, client_id: &str) -> bool {
        self.client_connections
            .lock()
            .unwrap()
            .values()
            .any(|effective| *effective.lock().unwrap() == client_id)
    }

    /// TS `scheduleOwnedWorkerCleanupForClient`.
    async fn schedule_owned_worker_cleanup_for_client(self: &Arc<Self>, client_id: &str) {
        for resident in self.registry.list().await {
            let owner = resident.descriptor.lock().await.owner_client_id.clone();
            if owner.as_deref() == Some(client_id) {
                self.schedule_owned_worker_cleanup(&resident).await;
            }
        }
    }

    /// Stop a client-owned worker [`OWNED_WORKER_DISCONNECT_GRACE`] after
    /// its owner's last connection closed (TS `scheduleOwnedWorkerCleanup`).
    /// A later arm replaces a pending timer; an owner connected at expiry
    /// keeps the worker.
    pub(super) async fn schedule_owned_worker_cleanup(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
    ) {
        let owner = resident.descriptor.lock().await.owner_client_id.clone();
        let Some(owner) = owner else { return };
        if self.client_connected(&owner) {
            return;
        }
        let supervisor = Arc::clone(self);
        let timer_resident = Arc::clone(resident);
        let deadline = tokio::time::Instant::now() + OWNED_WORKER_DISCONNECT_GRACE;
        let task = tokio::spawn(async move {
            tokio::time::sleep_until(deadline).await;
            // Clear this timer's own handle first, so a later arm can only
            // abort a sleeping timer, never a stop in progress. A newer arm's
            // handle in the slot means this timer was replaced (and aborted).
            {
                let mut slot = timer_resident.owner_cleanup.lock().unwrap();
                if slot.as_ref().map(tokio::task::AbortHandle::id) != Some(tokio::task::id()) {
                    return;
                }
                slot.take();
            }
            if supervisor.shutting_down.load(Ordering::SeqCst) {
                return;
            }
            if supervisor.client_connected(&owner) {
                return;
            }
            if timer_resident
                .descriptor
                .lock()
                .await
                .owner_client_id
                .as_deref()
                != Some(owner.as_str())
            {
                return;
            }
            // Skip if the worker was stopped or replaced since the arm.
            let Some(current) = supervisor.registry.get(&timer_resident.worker_id).await else {
                return;
            };
            if !Arc::ptr_eq(&current, &timer_resident) {
                return;
            }
            // Descriptor and registry reads can yield while the owner
            // reconnects. Recheck immediately before claiming the stop.
            if supervisor.client_connected(&owner) {
                return;
            }
            match supervisor.stop_worker(&timer_resident).await {
                Ok(()) => supervisor.log_line(&format!(
                    "stopped client-owned worker {} after its owner {owner} disconnected",
                    timer_resident.worker_id
                )),
                Err(error) => supervisor.log_line(&format!(
                    "could not clean up client-owned worker {}: {error:#}",
                    timer_resident.worker_id
                )),
            }
        });
        let previous = resident
            .owner_cleanup
            .lock()
            .unwrap()
            .replace(task.abort_handle());
        if let Some(previous) = previous {
            previous.abort();
        }
    }

    /// Handle one client command line: returns outbound lines in order and
    /// whether this client connection should stop.
    // The per-connection stream sender rides the same context bundle (lint budget +1).
    #[allow(clippy::too_many_arguments)]
    async fn dispatch_client(
        self: &Arc<Self>,
        line: &str,
        effective_client_id: &Arc<std::sync::Mutex<String>>,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
        roster_subscribed: &Arc<std::sync::atomic::AtomicBool>,
        connection: &Arc<crate::input_pause_lease::ClientConnectionState>,
        connection_id: &str,
        stream: &tokio::sync::mpsc::Sender<(Vec<Outbound>, bool)>,
    ) -> (Vec<Outbound>, bool) {
        let envelope = match parse_supervisor_command_line(line) {
            Ok(envelope) => envelope,
            Err(error) => {
                let id = salvage_id(line);
                // TS has two failure spellings: envelope/protocol failures answer
                // `command: "parse"`, while a known envelope holding an unknown or
                // malformed command type echoes that type.
                let salvaged_type = salvage_command_type(line);
                let type_name = if matches!(
                    error,
                    EnvelopeParseError::UnknownCommand(_) | EnvelopeParseError::Invalid(_)
                ) {
                    salvaged_type.as_deref().unwrap_or("parse")
                } else {
                    "parse"
                };
                return (
                    vec![Outbound::Line(response_line(&response_failure(
                        id.as_deref(),
                        type_name,
                        &error.to_string(),
                        None,
                    )))],
                    false,
                );
            }
        };
        let command_id = envelope.id.clone();
        // THE REQUEST'S OWN CLIENT ID, captured at parse time: the shutdown
        // attribution must name the client that SENT the shutdown, not whoever
        // spoke next (an envelope without a clientId rides the sticky id).
        let request_client_id = envelope
            .client_id
            .clone()
            .unwrap_or_else(|| effective_client_id.lock().unwrap().clone());
        if let Some(client_id) = envelope.client_id.clone() {
            *effective_client_id.lock().unwrap() = client_id;
        }
        // A prompt carrying an admissionId reserves it before dispatch (TS parse-time);
        // duplicates and empty ids answer the TS parse errors with `command: "parse"`.
        if let Some(admission_id) = crate::prompt_admission::input_admission_id(&envelope.command) {
            let active_session_id = crate::protocol::command_active_session_id(&envelope.command)
                .unwrap_or_default()
                .to_string();
            if let Err(error) = connection
                .prompt_admissions
                .register(&active_session_id, admission_id)
            {
                return (
                    vec![Outbound::Line(response_line(&response_failure(
                        Some(&command_id),
                        "parse",
                        &error,
                        None,
                    )))],
                    false,
                );
            }
        }
        let type_name = command_type_name(&envelope.command).to_string();
        // Terminal shutdown admission gate: once `shutting_down` has flipped, no later
        // client command may reach a worker (the stop pass may already be retiring it).
        if self.shutting_down.load(Ordering::SeqCst) {
            return (
                vec![Outbound::Line(response_line(&response_failure(
                    Some(&command_id),
                    &type_name,
                    "Supervisor is shutting down",
                    None,
                )))],
                false,
            );
        }
        let outcome = self
            .execute_parsed_command(
                &envelope.command,
                effective_client_id,
                &request_client_id,
                attached,
                roster_subscribed,
                connection,
                connection_id,
                command_id,
                type_name,
                stream,
            )
            .await;
        (
            outcome
                .0
                .into_iter()
                .map(Outbound::Line)
                .collect::<Vec<_>>(),
            outcome.1,
        )
    }
    /// The parsed-command dispatch of [`Self::dispatch_client`]: each domain
    /// handles its own commands and passes the rest to the next one; the last
    /// routes to the owning worker.
    #[allow(clippy::too_many_arguments)]
    async fn execute_parsed_command(
        self: &Arc<Self>,
        command: &DaemonCommand,
        effective_client_id: &Arc<std::sync::Mutex<String>>,
        request_client_id: &str,
        attached: &Arc<crate::supervisor::subscribers::ClientSubscriptions>,
        roster_subscribed: &Arc<std::sync::atomic::AtomicBool>,
        connection: &Arc<crate::input_pause_lease::ClientConnectionState>,
        connection_id: &str,
        command_id: String,
        type_name: String,
        stream: &tokio::sync::mpsc::Sender<(Vec<Outbound>, bool)>,
    ) -> (Vec<Value>, bool) {
        self.execute_daemon_command(CommandCtx {
            command,
            effective_client_id,
            request_client_id,
            attached,
            roster_subscribed,
            connection,
            connection_id,
            command_id,
            type_name,
            stream,
        })
        .await
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::supervisor::SupervisorOptions;
    use bh_types::daemon::DaemonWorkerDescriptor;
    use bh_types::platform::transport::TransportStream;
    use serde_json::json;
    use std::sync::Arc;
    use std::time::Duration;

    /// A response-write failure can retire the serve loop while an accepted
    /// shutdown task has not claimed its owner yet. Keep the receiver alive
    /// through that cleanup window, then release the real shutdown dispatch.
    #[tokio::test]
    async fn a_late_shutdown_cannot_send_into_a_retired_client_queue() {
        let dir = tempfile::TempDir::new().unwrap();
        let supervisor = Arc::new(
            Supervisor::new(SupervisorOptions {
                socket_path: dir.path().join("daemon.sock"),
                agent_dir: dir.path().join("agent"),
            })
            .expect("supervisor"),
        );
        let (dispatch_tx, mut dispatch_rx) = tokio::sync::mpsc::channel(1);
        let (release_tx, release_rx) = tokio::sync::oneshot::channel();
        let late_dispatch = {
            let supervisor = Arc::clone(&supervisor);
            tokio::spawn(async move {
                release_rx.await.expect("release the in-flight dispatch");
                let effective = Arc::new(std::sync::Mutex::new("shutdown-client".to_string()));
                let (targeted_tx, _targeted_rx) = tokio::sync::mpsc::channel(1);
                let attached = subscribers::ClientSubscriptions::new(
                    "shutdown-client".to_string(),
                    targeted_tx,
                );
                let roster = Arc::new(std::sync::atomic::AtomicBool::new(false));
                let connection = Arc::new(crate::input_pause_lease::ClientConnectionState::new());
                let command = json!({
                    "type": "command", "id": "late-stop",
                    "protocol": { "name": "beehive.daemon", "version": 7 },
                    "command": { "type": "shutdown", "force": true }
                })
                .to_string();
                let (lines, stop) = supervisor
                    .dispatch_client(
                        &command,
                        &effective,
                        &attached,
                        &roster,
                        &connection,
                        "shutdown-client",
                        &dispatch_tx,
                    )
                    .await;
                assert!(stop, "the real shutdown dispatch accepted the stop");
                let rejected = dispatch_tx.send((lines, stop)).await.is_err();
                if rejected {
                    supervisor.start_shutdown_if_owner("shutdown-client").await;
                }
                rejected
            })
        };
        assert!(supervisor.shutdown_owner.lock().unwrap().is_none());
        supervisor
            .retire_client_dispatches(&mut dispatch_rx, "shutdown-client")
            .await;
        assert!(!supervisor.accept_exit.load(Ordering::SeqCst));
        release_tx.send(()).expect("resume the in-flight shutdown");
        let rejected = tokio::time::timeout(Duration::from_secs(5), late_dispatch)
            .await
            .expect("late dispatch settles")
            .expect("late dispatch task");
        assert!(
            rejected,
            "a retired response queue accepted the shutdown bundle"
        );
        assert!(supervisor.shutting_down.load(Ordering::SeqCst));
        assert!(supervisor.shutdown_started.load(Ordering::SeqCst));
        assert!(
            supervisor.accept_exit.load(Ordering::SeqCst),
            "the failed-send fallback completed the stop pass"
        );
        // The caller still owns the receiver during this cleanup window.
        assert!(dispatch_rx.recv().await.is_none());
    }

    #[tokio::test]
    async fn a_shutdown_request_logs_its_client() {
        let dir = tempfile::TempDir::new().unwrap();
        let options = SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: dir.path().join("agent"),
        };
        let log_path = crate::paths::daemon_log_path(&options.socket_path, &options.agent_dir);
        let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
        let (server_side, client_side) = tokio::net::UnixStream::pair().expect("socket pair");
        let connection = {
            let supervisor = Arc::clone(&supervisor);
            let stream: Box<dyn TransportStream> = Box::new(server_side);
            tokio::spawn(async move { supervisor.handle_client(stream).await })
        };
        // The greeting arrives before the loop reads: consume it first.
        let (client_read, mut client_write) = client_side.into_split();
        let mut client = BufReader::new(client_read);
        let mut hello = String::new();
        client.read_line(&mut hello).await.expect("hello line");
        assert!(
            hello.contains("\"type\":\"daemon_hello\""),
            "the greeting: {hello}"
        );
        let envelope = json!({
            "type": "command",
            "id": "installer-stop",
            "protocol": {"name": "beehive.daemon", "version": 7},
            "clientId": "install-rust-sh",
            "command": {"type": "shutdown", "force": true, "id": "installer-stop"},
        });
        client_write
            .write_all((serde_json::to_string(&envelope).unwrap() + "\n").as_bytes())
            .await
            .expect("send the shutdown envelope");
        // The drain commits synchronously with the log line, so the log is the wait
        // point; the response and daemon_closing follow on their own schedule.
        let deadline = std::time::Instant::now() + Duration::from_secs(2);
        let log = loop {
            let log = std::fs::read_to_string(&log_path).unwrap_or_default();
            if log.contains("shutdown requested by client") {
                break log;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the shutdown request was never logged; log: {log}"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        };
        assert!(
            log.contains("shutdown requested by client install-rust-sh (command installer-stop)"),
            "the log names the requesting client and its command: {log}"
        );
        connection.abort();
    }

    #[tokio::test]
    async fn a_lagged_client_event_stream_is_logged() {
        use tokio::io::AsyncReadExt as _;
        let dir = tempfile::TempDir::new().unwrap();
        let options = SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: dir.path().join("agent"),
        };
        let log_path = crate::paths::daemon_log_path(&options.socket_path, &options.agent_dir);
        let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
        let (server_side, client_side) = tokio::net::UnixStream::pair().expect("socket pair");
        // The write half stays held so the connection's writes fail only when the test ends.
        let (client_read, _client_write) = client_side.into_split();
        let connection = {
            let supervisor = Arc::clone(&supervisor);
            let stream: Box<dyn TransportStream> = Box::new(server_side);
            tokio::spawn(async move { supervisor.handle_client(stream).await })
        };
        // The handshake greeting arrives before the loop's first poll.
        let mut client = BufReader::new(client_read);
        let mut hello = String::new();
        client.read_line(&mut hello).await.expect("hello line");
        assert!(
            hello.contains("\"type\":\"daemon_hello\""),
            "the greeting: {hello}"
        );
        // The greeting is written BEFORE the loop subscribes to the event ring, so the
        // flood waits for the subscription — sends into a receiver-less ring are dropped.
        let deadline = std::time::Instant::now() + Duration::from_secs(2);
        while supervisor.events.receiver_count() == 0 {
            assert!(
                std::time::Instant::now() < deadline,
                "the connection loop never subscribed"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        // Flood the ring past its capacity with frames too big for the client's socket
        // buffer: the loop parks in its event write and its receiver falls out of the
        let capacity = crate::backpressure::EVENT_RING_CAPACITY;
        let padding = "x".repeat(2048);
        let flood = capacity + 2048;
        for index in 0..flood {
            let _ = supervisor.events.send((
                ClientRouting::Broadcast,
                std::sync::Arc::new(json!({
                    "type": "session_event", "index": index, "padding": padding
                })),
            ));
        }
        // Drain the parked connection while watching for the log line: the loop unparks
        // as the reader frees the buffer, and its next event read reports the dropped span.
        let mut buffer = vec![0u8; 64 * 1024];
        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        let log = loop {
            let log = std::fs::read_to_string(&log_path).unwrap_or_default();
            if log.contains("lagged on the event ring") {
                break log;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "the lagged drain was never logged; log: {log}"
            );
            match tokio::time::timeout(Duration::from_millis(150), client.read(&mut buffer)).await {
                Ok(Ok(_) | Err(_)) => {}
                Err(_) => tokio::time::sleep(Duration::from_millis(25)).await,
            }
        };
        let line = log
            .lines()
            .rev()
            .find(|line| line.contains("lagged on the event ring"))
            .expect("the lag line");
        assert!(
            line.contains("events dropped"),
            "the log names the dropped count: {line}"
        );
        connection.abort();
    }

    // One real connection speaking for `client_id`, driven through its
    // first response so the envelope id is the connection's effective
    // id before it closes. "Closed" = drop the write half (EOF) and
    // await the connection task, which runs the disconnect cleanup.
    async fn connect_as(
        supervisor: &Arc<Supervisor>,
        client_id: &str,
    ) -> (
        tokio::task::JoinHandle<Result<()>>,
        tokio::net::unix::OwnedWriteHalf,
    ) {
        let (server_side, client_side) = tokio::net::UnixStream::pair().expect("socket pair");
        let connection = {
            let supervisor = Arc::clone(supervisor);
            let stream: Box<dyn TransportStream> = Box::new(server_side);
            tokio::spawn(async move { supervisor.handle_client(stream).await })
        };
        let (client_read, mut client_write) = client_side.into_split();
        let mut client = BufReader::new(client_read);
        let mut hello = String::new();
        client.read_line(&mut hello).await.expect("hello line");
        let envelope = json!({
            "type": "command",
            "id": format!("{client_id}-command"),
            "protocol": {"name": "beehive.daemon", "version": 7},
            "clientId": client_id,
            "command": {"type": "roster_unsubscribe", "id": format!("{client_id}-command")},
        });
        client_write
            .write_all((serde_json::to_string(&envelope).unwrap() + "\n").as_bytes())
            .await
            .expect("send the id envelope");
        let mut response = String::new();
        client.read_line(&mut response).await.expect("the response");
        assert!(
            response.contains("\"success\":true"),
            "the roster_unsubscribe response: {response}"
        );
        (connection, client_write)
    }

    /// Reconnecting while an expired timer waits on the descriptor must
    /// prevent a stop. The first connectivity check already happened when
    /// the slot clears, but the descriptor read can yield to a new client.
    #[tokio::test]
    async fn reconnect_during_expired_cleanup_keeps_owned_worker() {
        let dir = tempfile::TempDir::new().unwrap();
        let supervisor = Arc::new(
            Supervisor::new(SupervisorOptions {
                socket_path: dir.path().join("daemon.sock"),
                agent_dir: dir.path().join("agent"),
            })
            .expect("supervisor"),
        );
        let descriptor: DaemonWorkerDescriptor = serde_json::from_value(json!({
            "version": 2,
            "workerId": "w-reconnect",
            "pid": 0,
            "socketPath": "/tmp/none.sock",
            "recoveryJournalPath": "/tmp/none.jsonl",
            "supervisorSocketPath": "/tmp/none.sock",
            "authenticationToken": "token",
            "rootActiveSessionId": "w-reconnect",
            "ownerClientId": "acp:reconnect",
            "createdAt": "t",
            "updatedAt": "t",
            "lifecycle": "ready",
            "createCommand": {},
            "consecutiveFailures": 0,
        }))
        .expect("descriptor");
        let resident = ResidentWorker::new(
            "w-reconnect".to_string(),
            descriptor,
            dir.path().join("w-reconnect.json"),
        );
        supervisor.registry.insert(Arc::clone(&resident)).await;
        let (first, first_write) = connect_as(&supervisor, "acp:reconnect").await;
        drop(first_write);
        first.await.expect("first connection").unwrap();
        assert!(resident.owner_cleanup.lock().unwrap().is_some());

        // Hold the descriptor AFTER arming, while the expired timer passes
        // its first client_connected check and waits to read ownership.
        let guard = resident.descriptor.lock().await;
        tokio::time::pause();
        tokio::time::advance(OWNED_WORKER_DISCONNECT_GRACE + Duration::from_secs(1)).await;
        for _ in 0..8 {
            tokio::task::yield_now().await;
        }
        assert!(
            resident.owner_cleanup.lock().unwrap().is_none(),
            "timer expired"
        );
        let (reconnected, reconnected_write) = connect_as(&supervisor, "acp:reconnect").await;
        drop(guard);
        for _ in 0..8 {
            tokio::task::yield_now().await;
        }
        assert!(
            supervisor.registry.get("w-reconnect").await.is_some(),
            "reconnected owner keeps worker even when old timer expired"
        );
        assert!(
            resident.descriptor.lock().await.stop_requested_at.is_none(),
            "reconnect must veto the stop tombstone"
        );
        drop(reconnected_write);
        reconnected.await.expect("reconnected connection").unwrap();
    }

    /// A client-owned worker stops 30 seconds after its owner's LAST
    /// connection closes (the TS `scheduleOwnedWorkerCleanup` port): a
    /// second connection of the same client id (one process, several
    /// connections) keeps the worker, an owner that reconnects inside
    /// the grace keeps it, and the stop waits out the full grace instead
    /// of firing at the disconnect.
    #[tokio::test]
    async fn a_client_owned_worker_stops_after_its_owner_s_last_connection_closes() {
        let dir = tempfile::TempDir::new().unwrap();
        let supervisor = Arc::new(
            Supervisor::new(SupervisorOptions {
                socket_path: dir.path().join("daemon.sock"),
                agent_dir: dir.path().join("agent"),
            })
            .expect("supervisor"),
        );
        let descriptor: DaemonWorkerDescriptor = serde_json::from_value(json!({
            "version": 2,
            "workerId": "w-owned",
            "pid": 0,
            "socketPath": "/tmp/none.sock",
            "recoveryJournalPath": "/tmp/none.jsonl",
            "supervisorSocketPath": "/tmp/none.sock",
            "authenticationToken": "token",
            "rootActiveSessionId": "w-owned",
            "ownerClientId": "acp:1",
            "createdAt": "t",
            "updatedAt": "t",
            "lifecycle": "ready",
            "createCommand": {},
            "consecutiveFailures": 0,
        }))
        .expect("descriptor");
        let resident = ResidentWorker::new(
            "w-owned".to_string(),
            descriptor,
            dir.path().join("w-owned.json"),
        );
        supervisor.registry.insert(Arc::clone(&resident)).await;

        // Phase 1: two connections speak for acp:1; closing one must leave
        // the worker alone while the other still holds the id.
        let (a, a_write) = connect_as(&supervisor, "acp:1").await;
        let (b, b_write) = connect_as(&supervisor, "acp:1").await;
        drop(a_write);
        a.await.expect("connection a's task").unwrap();
        // Phase 2: the last connection closes -> the grace timer is armed.
        drop(b_write);
        b.await.expect("connection b's task").unwrap();
        // Phase 3: the owner reconnects well inside the grace.
        let (c, c_write) = connect_as(&supervisor, "acp:1").await;
        // Phase 4: the timer expires with the reconnected owner live, so
        // it must leave the worker alone.
        tokio::time::pause();
        tokio::time::advance(OWNED_WORKER_DISCONNECT_GRACE + Duration::from_secs(1)).await;
        for _ in 0..8 {
            tokio::task::yield_now().await;
        }
        assert!(
            resident.owner_cleanup.lock().unwrap().is_none(),
            "the expiry ran"
        );
        assert!(
            supervisor.registry.get("w-owned").await.is_some(),
            "the reconnecting owner keeps its worker"
        );
        // Phase 5: the last connection closes with no timer pending, so a
        // fresh grace runs: the worker keeps running a grace-minus-a-
        // second past the disconnect, then stops.
        drop(c_write);
        c.await.expect("connection c's task").unwrap();
        tokio::time::advance(OWNED_WORKER_DISCONNECT_GRACE.saturating_sub(Duration::from_secs(1)))
            .await;
        for _ in 0..8 {
            tokio::task::yield_now().await;
        }
        assert!(
            supervisor.registry.get("w-owned").await.is_some(),
            "the worker keeps running inside the grace"
        );
        tokio::time::advance(Duration::from_secs(2)).await;
        let stopped = tokio::time::timeout(Duration::from_secs(5), async {
            while supervisor.registry.get("w-owned").await.is_some() {
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await;
        assert!(stopped.is_ok(), "the owned worker was never stopped");
    }
}
