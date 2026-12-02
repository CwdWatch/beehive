//! The two pumps of a worker connection: the writer drains queued requests
//! onto the worker socket, the reader routes responses to their pending
//! requests and forwards session events to attached clients.

use super::routing::fail_unsent_request;
use super::{
    json, write_frame, Arc, ClientRouting, Ordering, PrivateFrameReader, ResidentWorker,
    Supervisor, Value, WorkerReply, WorkerRequest, DEFAULT_PRIVATE_FRAME_LIMITS,
};
use crate::registry::WorkerRelay;
use bh_types::platform::transport::{AsyncReadHalf, AsyncWriteHalf};
use tokio::sync::mpsc;

/// Writer pump: holds only a weak resident reference — a strong one would keep
/// `cmd_tx` alive and park this pump forever after the resident is dropped.
pub(super) fn spawn_writer_pump(
    mut writer: Box<dyn AsyncWriteHalf>,
    mut cmd_rx: mpsc::Receiver<WorkerRequest>,
    resident: &Arc<ResidentWorker>,
    connection_epoch: u64,
) -> tokio::task::JoinHandle<()> {
    let writer_resident = Arc::downgrade(resident);
    tokio::spawn(async move {
        while let Some(request) = cmd_rx.recv().await {
            let header = json!({
                "kind": "command",
                "requestId": request.request_id,
                "commandType": request.command_type,
            });
            let written = write_frame(
                &mut writer,
                &header,
                &serde_json::to_vec(&request.payload).unwrap_or_default(),
                DEFAULT_PRIVATE_FRAME_LIMITS,
            )
            .await;
            if std::env::var("PA_DAEMON_DEBUG").is_ok() {
                eprintln!(
                    "[supervisor] wrote worker frame {}: {:?}",
                    request.command_type,
                    written
                        .as_ref()
                        .map(|()| "ok")
                        .map_err(std::string::ToString::to_string)
                );
            }
            if written.is_err() {
                // The frame never fully reached the worker (a dead or mid-replacement
                // socket): resolve it with the not-connected failure so a route may
                // safely retry it.
                if let Some(resident) = writer_resident.upgrade() {
                    fail_unsent_request(&resident, &request.request_id).await;
                }
                break;
            }
        }
        // Requests still queued when the pump ends were never written:
        // provably unsent, so they carry the same retryable failure.
        cmd_rx.close();
        if let Some(resident) = writer_resident.upgrade() {
            while let Ok(request) = cmd_rx.try_recv() {
                fail_unsent_request(&resident, &request.request_id).await;
            }
            resident.note_connection_lost(connection_epoch).await;
        }
    })
}

impl Supervisor {
    /// Reader pump: route responses to pending requests, forward session events.
    pub(super) fn spawn_reader_pump(
        self: &Arc<Self>,
        reader: Box<dyn AsyncReadHalf>,
        resident: &Arc<ResidentWorker>,
        connection_epoch: u64,
    ) -> tokio::task::JoinHandle<()> {
        let reader_resident = Arc::clone(resident);
        let reader_supervisor = Arc::clone(self);
        tokio::spawn(async move {
            let mut reader = PrivateFrameReader::new(reader, DEFAULT_PRIVATE_FRAME_LIMITS);
            while let Ok(Some(frame)) = reader.read_frame().await {
                if std::env::var("PA_DAEMON_DEBUG").is_ok() {
                    eprintln!(
                        "[supervisor] worker frame: {:?}",
                        frame.header.get("outboundType")
                    );
                }
                reader_supervisor
                    .handle_worker_frame(&reader_resident, connection_epoch, frame)
                    .await;
            }
            // The connection is gone: no reply can arrive on it any
            // more (TS `notifyClosed` -> `rejectAll`); each waiting
            // route fails with the dropped-request error. A stale
            // reader drops nothing - the newer connection's handshake
            // inserts only after its epoch bump.
            {
                let mut pending = reader_resident.pending.lock().await;
                if reader_resident.connection_is_current(connection_epoch) {
                    pending.clear();
                }
            }
            reader_resident.note_connection_lost(connection_epoch).await;
            // The connection ended (EOF or frame error): a run without an abort request
            // dies with the worker; an abort-requested run is declared terminal
            // immediately — the record must be durable before the relaunch replays.
            if reader_resident.connection_is_current(connection_epoch) {
                reader_supervisor
                    .declare_compaction_terminal(&reader_resident, || {
                        reader_resident.compaction.observe_worker_gone()
                    })
                    .await;
            }
        })
    }

    /// Route one frame the worker sent: a response to its pending request, a
    /// session event to the attached clients, or a catalog invalidation to
    /// every client.
    async fn handle_worker_frame(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        connection_epoch: u64,
        frame: crate::framing::PrivateFrame,
    ) {
        let outbound_type = crate::protocol::string_or_empty(frame.header.get("outboundType"));
        let request_id = crate::protocol::string_or_empty(frame.header.get("requestId"));
        if outbound_type == "response" {
            // The response rides as bytes: the route splices the client's command
            // id in front of the worker's own line; the bookkeeping scalars travel
            // in the frame's routing header.
            if let Some(reply) = resident.pending.lock().await.remove(&request_id) {
                let relay = WorkerRelay {
                    success: frame.header.get("ok").and_then(Value::as_bool),
                    active_session_id: frame
                        .header
                        .get("activeSessionId")
                        .and_then(Value::as_str)
                        .map(str::to_string),
                    payload: frame.payload,
                };
                let _ = reply.send(WorkerReply::Relayed(relay));
            }
            return;
        }
        let Ok(payload) = serde_json::from_slice::<Value>(&frame.payload) else {
            return;
        };
        if outbound_type == "session_event" {
            let active_session_id = payload
                .get("activeSessionId")
                .and_then(Value::as_str)
                .map(str::to_string);
            // The abort supervision rides the forwarded events: `compaction_start`
            // arms the token, a settled `compaction_end` clears it; only live
            // frames drive it.
            if let Some(event) = payload
                .get("event")
                .filter(|_| resident.connection_is_current(connection_epoch))
            {
                match event.get("type").and_then(Value::as_str) {
                    Some("compaction_start") => {
                        let carried_abort = resident.compaction.arm(
                            active_session_id.as_deref().unwrap_or_default(),
                            event
                                .get("reason")
                                .and_then(Value::as_str)
                                .unwrap_or_default(),
                        );
                        // A pending fallback abort rode this start frame
                        // onto the run it reveals: the carried epoch needs
                        // its own watcher (the old epoch never matches again).
                        if let Some(epoch) = carried_abort {
                            let supervisor = Arc::clone(self);
                            let resident = Arc::clone(resident);
                            tokio::spawn(async move {
                                supervisor
                                    .watch_unresolved_compaction_abort(resident, epoch)
                                    .await;
                            });
                        }
                    }
                    Some("compaction_end") => {
                        let clear_error = self
                            .with_compaction_journal(|journal| {
                                resident.compaction.observe_end();
                                if let Some(active_session_id) = active_session_id.as_deref() {
                                    journal.clear(active_session_id)?;
                                }
                                Ok(())
                            })
                            .err();
                        if let Some(error) = clear_error {
                            self.log_line(&format!(
                                "terminal compaction journal clear failed for {active_session_id:?}: {error:#}"
                            ));
                        }
                    }
                    _ => {}
                }
            }
            // The send-time delivery pass (TS `handleWorkerFrame` parity):
            // attached connections get the frame; an event without an active
            // session id is dropped, not broadcast.
            if let Some(active_session_id) = active_session_id {
                self.publish_session_event(&active_session_id, &std::sync::Arc::new(payload));
            }
        } else if outbound_type == "side_question_event" {
            let active_session_id = payload
                .get("activeSessionId")
                .and_then(Value::as_str)
                .map(str::to_string);
            if let Some(active_session_id) = active_session_id {
                self.publish_session_event(&active_session_id, &std::sync::Arc::new(payload));
            }
        } else if outbound_type == "heartbeats_changed" {
            // The worker's own catalog changed: its last-good snapshot can no longer be
            // trusted as fresh (Rust bumps the generation, so an in-flight read can
            // never publish over this invalidation), and every client re-reads.
            resident
                .heartbeat_snapshot_generation
                .fetch_add(1, Ordering::Relaxed);
            let _ = self
                .events
                .send((ClientRouting::Broadcast, std::sync::Arc::new(payload)));
        }
    }
}
