//! One agent turn: the runner that admits queued input, drives the
//! engine, and settles the result.
use super::summary::emit_action_update_raw;
use super::turn_events::{ProviderRoute, TurnEventSink, TurnSettleState};
use super::{
    checkpoint_queue_recovery, compact_action_label, emit_refinement_event_for_session,
    emit_refinement_row, emit_worker_event_with, gather_delivery_batch, json, oneshot,
    persist_custom_row, session_snapshot, take_held_low_notice, EngineEvent, EventPump, Lane,
    Notify, PromptRequest, QueueCheckpoint, QueuePriority, QueuedItem, SessionActionSnapshot,
    SessionCore, SessionEngine, TurnSettle, Value, WorkerRecoveryJournal,
    INBOX_LOW_PIGGYBACK_QUEUE_KEY,
};

use std::sync::{Arc, Mutex};

pub(super) struct TurnRunner {
    pub(crate) core: Arc<Mutex<SessionCore>>,
    pub(super) input_pauses: crate::session_input_pause::InputPauseTable,
    /// The prompt-admission registry: an admitted prompt clears when its
    /// turn settles.
    pub(super) prompt_admissions: crate::prompt_admission::WorkerAdmissions,
    pub(super) work_notify: Arc<Notify>,
    pub(super) idle_notify: Arc<Notify>,
    pub(crate) events: Arc<EventPump>,
    pub(super) engine: std::sync::Arc<dyn SessionEngine>,
    /// The concrete engine exposes the current session's inbox slot. Scripted
    /// workers have no inbox and skip low-priority turn-boundary delivery.
    pub(super) agent_engine: Option<std::sync::Arc<crate::agent_engine::AgentSessionEngine>>,
    pub(super) recovery: Arc<Mutex<Option<WorkerRecoveryJournal>>>,
    pub(super) active_session_id: String,
    pub(super) roster_pushes: crate::roster_activity::RosterPushQueue,
    /// The idle passivation's live-bash gate.
    pub(super) user_bash: std::sync::Arc<crate::user_bash::UserBash>,
    pub(super) passivation: PassivationContext,
    /// The shared pane-reporter slot (the Worker's `herdr` field): the
    /// runner reads it at every boundary so a create-time rebind is always
    /// current.
    pub(super) herdr: std::sync::Arc<std::sync::Mutex<crate::herdr::HerdrReporter>>,
}

/// The idle-passivation context on the turn runner: the worker token
/// for the graceful-stop request.
pub(super) struct PassivationContext {
    pub(super) agent_dir: std::path::PathBuf,
    pub(super) link: std::sync::Arc<crate::supervisor_link::SupervisorLink>,
    pub(super) worker_token: String,
}

impl TurnRunner {
    fn attach_held_low_notice(&self, items: &mut Vec<QueuedItem>) {
        let Some(first) = items.first() else {
            return;
        };
        let Some(inbox) = self.agent_engine.as_ref().and_then(|engine| engine.inbox()) else {
            return;
        };
        let first_is_custom = first.custom_message.is_some();
        let policy = first.policy;
        let Some(notice) = take_held_low_notice(&inbox, policy) else {
            return;
        };
        items.push(notice);
        // An ordinary prompt follows the attributed inbox row. A custom wake
        // (including heartbeat) must remain the primary custom row, so the low
        // count rides as its trailing batch text instead.
        if !first_is_custom {
            items.rotate_right(1);
        }
    }

    /// Settle a wake turn started only by background items: unread mail the agent
    /// never read makes it an ignored wake, and the limit-th one in a row pauses
    /// background wakes.
    async fn count_ignored_wake(&self) {
        let unread = self
            .agent_engine
            .as_ref()
            .and_then(|engine| engine.inbox())
            .map_or(0, |inbox| inbox.count().0);
        if self.core.lock().unwrap().settle_background_wake(unread) {
            self.engine.note_background_wakes_paused().await;
            self.push_roster_delta();
        }
    }

    pub(super) async fn run(self) {
        loop {
            let engine = self.engine.clone();
            let item: Option<(Lane, Vec<QueuedItem>)> = {
                let mut core = self.core.lock().unwrap();
                if core.shutdown_requested {
                    drop(core);
                    // The shutdown handler waits on the idle notify before
                    // disposing the kernel; the runner's last chance to fire it.
                    self.idle_notify.notify_waiters();
                    return;
                }
                // A cleared suspension alone must not admit: a manual
                // compaction is a busy state the resume sites do NOT clear.
                // Paused background wakes stay queued until a waking item arrives: a human
                // or pinned row, or an arrival batch holding a high-priority message.
                let background_held = core.holds_background_wakes();
                if self.input_pauses.paused()
                    || core.queued_input_suspended
                    || core.compacting
                    || background_held
                {
                    core.busy = false;
                    None
                } else if core.steering.front().is_some() {
                    let mut items = gather_delivery_batch(&mut core, Lane::Steering);
                    self.attach_held_low_notice(&mut items);
                    core.running_admission_ids = items
                        .iter()
                        .filter_map(|item| item.admission_id.clone())
                        .collect();
                    core.busy = true;
                    core.start_compaction_clock();
                    core.abort_requested = false;
                    core.retry_abort_requested = false;
                    core.running_tool_calls.clear();
                    Some((Lane::Steering, items))
                } else if core.follow_up.front().is_some() {
                    let mut items = gather_delivery_batch(&mut core, Lane::FollowUp);
                    self.attach_held_low_notice(&mut items);
                    core.running_admission_ids = items
                        .iter()
                        .filter_map(|item| item.admission_id.clone())
                        .collect();
                    core.busy = true;
                    core.abort_requested = false;
                    core.start_compaction_clock();
                    core.retry_abort_requested = false;
                    core.running_tool_calls.clear();
                    Some((Lane::FollowUp, items))
                } else {
                    core.busy = false;
                    None
                }
            };
            if let Some((lane, items)) = item {
                // No pickup checkpoint: admission recorded its busy evidence; the
                // settle's `turn_end` verdict parks the session later. The item leaves
                // the queue projection BEFORE its turn starts (a stale row would
                // reject a browse edit).
                let visible_index = items.iter().position(|item| item.queue_visible);
                let anchor = visible_index.map(|index| &items[index]);
                let background_only = items
                    .iter()
                    .all(|item| item.priority == QueuePriority::Background);
                {
                    let mut core = self.core.lock().unwrap();
                    core.inbox_read_since_pickup = false;
                    core.tool_uses_at_pickup = core.tool_use_count;
                    if !background_only {
                        core.ignored_background_wakes = 0;
                    }
                    if let Some(anchor) = anchor {
                        core.active_action = Some(crate::types::SessionActionActive {
                            kind: "turn".to_string(),
                            phase: "preparing".to_string(),
                            label: Some(compact_action_label(
                                anchor.preview.as_deref().unwrap_or(&anchor.message),
                            )),
                        });
                    }
                    let snapshot = Self::snapshot_from(&core);
                    drop(core);
                    emit_action_update_raw(&self.core, &self.events, &snapshot);
                }
                self.push_roster_delta();
                self.run_turn(engine, lane, items).await;
                if background_only {
                    self.count_ignored_wake().await;
                }
            } else {
                self.idle_notify.notify_waiters();
                // Every park re-stamps the activity end: the idle-eviction
                // window measures from the TRUE last activity.
                {
                    let mut core = self.core.lock().unwrap();
                    core.last_activity_ms = crate::util::now_ms();
                }
                // A parked parent-owned child releases its kernel with
                // a snapshot flush; the next kernel use revives it.
                self.maybe_release_settled_child_kernel().await;
                // The whole-worker idle passivation (TS's
                // `idleEvictionMinutes` tier, worker-driven): the same park
                // state the kernel release proved, plus the idle clock. The
                // window arms for any idle unattached session under a live
                // threshold; the select's notified arm is the wake path — a
                // queued delivery wins the race and the next park re-arms.
                match self.idle_passivation_window() {
                    Some(remaining) => {
                        tokio::select! {
                            () = self.work_notify.notified() => {}
                            () = tokio::time::sleep(remaining) => {
                                self.maybe_request_idle_passivation().await;
                            }
                        }
                    }
                    None => {
                        self.work_notify.notified().await;
                    }
                }
            }
        }
    }

    /// Release a parked parent-owned child's kernel; the engine owns the
    /// remaining gates. Failure leaves the kernel resident.
    async fn maybe_release_settled_child_kernel(&self) {
        let release = {
            let core = self.core.lock().unwrap();
            core.rlm_depth > 0
                && core.attached_client_ids.is_empty()
                && !core.compacting
                && !core.shutdown_requested
        };
        if release {
            self.engine.release_settled_child_kernel().await;
        }
    }

    /// The idle-eviction window for an unowned session (TS's
    /// `idleEvictionMinutes` consumer, worker-side; TS `canEvictWorker`
    /// reaches roots and children alike): `Some(remaining)` when the
    /// park state holds (unattached, not compacting, not shutting down,
    /// no live background bash, no queued input in the lanes — TS
    /// `isSessionActive`'s pending-prompt-admissions arm) and the
    /// setting is a live threshold; `None` otherwise (attached
    /// sessions, `"off"`, and any state the engine gates would reject
    /// stay parked without a timer). The client-owned refusal is
    /// supervisor-side (the descriptor's `ownerClientId`). The engine gate
    /// (`SessionEngine::can_passivate_worker`) is re-checked at the fire
    /// inside [`Self::maybe_request_idle_passivation`] — the
    /// fresh-snapshot fence — so this window only decides whether to
    /// arm.
    pub(super) fn idle_passivation_window(&self) -> Option<std::time::Duration> {
        let (attached, compacting, shutdown, queued, last_activity, cwd) = {
            let core = self.core.lock().unwrap();
            (
                core.attached_client_ids.is_empty(),
                core.compacting,
                core.shutdown_requested,
                // Queued work lives only on this resident worker, so
                // the passivation must never discard it.
                !core.steering.is_empty()
                    || !core.follow_up.is_empty()
                    || !core.pending_next_turn.is_empty()
                    // A paused pump or an input pause keeps the session resident:
                    // a revival starts un-suspended and would accept a post-abort prompt.
                    || core.queued_input_suspended
                    || self.input_pauses.paused(),
                core.last_activity_ms,
                core.cwd.clone(),
            )
        };
        if !attached || compacting || shutdown || queued {
            return None;
        }
        // A live background bash keeps the worker resident (a snapshot
        // cannot resurrect a live process).
        if self.user_bash.is_running() {
            return None;
        }
        let settings =
            bh_core::settings::SettingsManager::create(&cwd, &self.passivation.agent_dir);
        let minutes = match settings.get_idle_eviction() {
            bh_core::settings::IdleEviction::Off => return None,
            bh_core::settings::IdleEviction::Minutes(minutes) => minutes,
        };
        let now = crate::util::now_ms();
        let idle_ms = now.saturating_sub(last_activity);
        let threshold_ms = minutes.saturating_mul(60_000);
        Some(std::time::Duration::from_millis(
            threshold_ms.saturating_sub(idle_ms),
        ))
    }

    /// Re-check the gates on a fresh snapshot, then ask the supervisor
    /// for the graceful stop. A failed request leaves the worker resident.
    pub(super) async fn maybe_request_idle_passivation(&self) {
        let (attached, compacting, shutdown, queued, last_activity, cwd) = {
            let core = self.core.lock().unwrap();
            (
                core.attached_client_ids.is_empty(),
                core.compacting,
                core.shutdown_requested,
                !core.steering.is_empty()
                    || !core.follow_up.is_empty()
                    || !core.pending_next_turn.is_empty()
                    || core.queued_input_suspended
                    || self.input_pauses.paused(),
                core.last_activity_ms,
                core.cwd.clone(),
            )
        };
        // Any state change since the window armed cancels the
        // passivation.
        if !attached || compacting || shutdown || queued {
            return;
        }
        if self.user_bash.is_running() {
            return;
        }
        let settings =
            bh_core::settings::SettingsManager::create(&cwd, &self.passivation.agent_dir);
        let minutes = match settings.get_idle_eviction() {
            bh_core::settings::IdleEviction::Off => return,
            bh_core::settings::IdleEviction::Minutes(minutes) => minutes,
        };
        // The idle threshold still holds on the fresh clock.
        if crate::util::now_ms().saturating_sub(last_activity) < minutes.saturating_mul(60_000) {
            return;
        }
        // The engine gate's one definition lives with the engine
        // (`SessionEngine::can_passivate_worker`); a failing worker stays resident.
        if !self.engine.can_passivate_worker().await {
            return;
        }
        // The post-await revalidation (the fresh bots' race findings):
        // the engine gate's await opened a window - a bash admitted, a
        // prompt parked in a lane, a replay prefix restored, a manual
        // compaction started, a CLIENT ATTACHED, or the worker's own
        // graceful SHUTDOWN starting during it must all cancel the stop
        // (the shutdown would cancel the compaction and disconnect the
        // new client; a stop ask under a running shutdown races the
        // worker's own exit). The shutdown arm is stricter than TS:
        // daemon-mode.ts `passivateSession` checks `shuttingDown` only
        // BEFORE its fresh-snapshot await, not after it. The bash that
        // started in the window keeps the worker resident exactly like
        // the pre-gate check.
        {
            let core = self.core.lock().unwrap();
            if core.compacting
                || core.shutdown_requested
                || core.queued_input_suspended
                || !core.attached_client_ids.is_empty()
                || !core.steering.is_empty()
                || !core.follow_up.is_empty()
                || !core.pending_next_turn.is_empty()
            {
                return;
            }
        }
        if self.input_pauses.paused() {
            return;
        }
        if self.user_bash.is_running() {
            return;
        }
        let command = serde_json::json!({
            "type": "worker_idle_passivation",
            "workerToken": self.passivation.worker_token,
            "idleMinutes": minutes,
        });
        // The timeout only bounds the ask, not the stop: the supervisor's
        // stop path runs the routed shutdown back into this worker.
        let _ = self
            .passivation
            .link
            .request(command, std::time::Duration::from_secs(30))
            .await;
    }

    /// Push a roster delta after a busy flip, so subscribed clients see
    /// live status; the queue's consumer coalesces any racing flush.
    pub(crate) fn push_roster_delta(&self) {
        self.roster_pushes.push();
    }

    /// One delivery: the first item anchors the turn and the rest ride
    /// as co-delivered user rows of the same run.
    pub(super) async fn run_turn(
        &self,
        engine: std::sync::Arc<dyn SessionEngine>,
        lane: Lane,
        mut items: Vec<QueuedItem>,
    ) {
        let Some((first, batched)) = items.split_first() else {
            return;
        };
        self.emit_turn_event(json!({ "type": "agent_start" }));
        self.emit_turn_event(json!({ "type": "turn_start" }));
        // The pane reporter's run boundary (TS `agent_start`): working.
        self.herdr.lock().unwrap().run_started();
        engine.on_turn_start();

        let prompt_index = {
            let core = self.core.lock().unwrap();
            core.store
                .as_ref()
                .map_or(0, crate::session_store::SessionFile::message_count)
                / 2
        };
        let request = Self::prompt_request(first, batched, lane);
        // `message_update` frames park in a single slot; other frames go
        // out direct, flushing the parked update first (wire order matches
        // event-sequence order).
        let coalescer = {
            let core = self.core.lock().unwrap();
            Arc::new(crate::streaming::TurnStreamCoalescer::new(
                core.active_session_id.clone(),
                core.generation.clone(),
            ))
        };
        let flusher = {
            let coalescer = Arc::clone(&coalescer);
            let events = self.events.clone();
            tokio::spawn(async move {
                loop {
                    tokio::time::sleep(crate::streaming::UPDATE_FLUSH_INTERVAL).await;
                    if !coalescer.flush_pending(&events) {
                        break;
                    }
                }
            })
        };
        let engine = engine.clone();
        let core = Arc::clone(&self.core);
        let events = self.events.clone();
        // Own engine clone, fenced on the session identity it serviced:
        // a branch move or replacement swaps the store mid-review.
        let review_engine = std::sync::Arc::clone(&engine);
        let settle_engine = std::sync::Arc::clone(&engine);
        let review_session_id = {
            let core = self.core.lock().unwrap();
            core.store
                .as_ref()
                .map_or_default(|store| store.session_id().to_string())
        };
        // The settled outcome reaches the waiting prompt only at full
        // settle: resolving at `Done` queued a follow-up behind the
        // indefinite suspension.
        let settled_admissions: Vec<String> = items
            .iter()
            .filter_map(|item| item.admission_id.clone())
            .collect();
        // The done senders leave the items behind (done = None): on
        // shutdown, the batch's unaccepted tail returns to its lane below.
        let items_done: Vec<oneshot::Sender<TurnSettle>> = items
            .iter_mut()
            .filter_map(|item| item.done.take())
            .collect();
        let shared = Arc::new(TurnSettleState::new());
        let batch_len = items.len();
        let mut sink = TurnEventSink {
            core: Arc::clone(&core),
            events: Arc::clone(&events),
            engine: Arc::clone(&engine),
            herdr: Arc::clone(&self.herdr),
            coalescer: Arc::clone(&coalescer),
            shared: Arc::clone(&shared),
            route: ProviderRoute {
                runtime: tokio::runtime::Handle::current(),
                link: Arc::clone(&self.passivation.link),
                source: self.active_session_id.clone(),
            },
            agent_dir: crate::paths::agent_dir().unwrap_or_default(),
            batch_len,
            emitting_prefix_rows: false,
            engine_turn_ended: false,
            accepted_rows: 0,
            active_running: false,
            last_retry_error: None,
            held_run_end: None,
        };
        let turn = tokio::task::spawn_blocking(move || {
            let aborted_probe = {
                let core = Arc::clone(&core);
                // `abort_retry` stops an in-flight retry without
                // aborting the turn itself.
                move || {
                    core.lock().unwrap().abort_requested
                        || core.lock().unwrap().retry_abort_requested
                }
            };
            let parked = {
                let mut core = core.lock().unwrap();
                std::mem::take(&mut core.pending_next_turn)
            };
            sink.emitting_prefix_rows = !parked.is_empty();
            for row in parked {
                if !sink.emit(EngineEvent::CustomMessage(row)) {
                    break;
                }
            }
            sink.emitting_prefix_rows = false;
            // Sample the worker-owned leaf in memory before accepted rows
            // persist. The engine stays lazy and the accepted event stays first.
            let (file_backed, prompt_context_leaf) = {
                let core = core.lock().unwrap();
                core.store.as_ref().map_or((false, None), |store| {
                    (
                        !store.path.as_os_str().is_empty(),
                        store.leaf_id().map(str::to_string),
                    )
                })
            };
            // noSession's in-memory prefix IDs do not identify any durable
            // context the engine can restore. Only file-backed stores supply
            // this boundary; their missing-ID validation remains strict.
            if file_backed {
                engine.set_prompt_context_boundary(prompt_context_leaf);
            }
            engine.run_prompt(prompt_index, request, &aborted_probe, &mut |event| {
                sink.emit(event)
            });
            sink.held_run_end
        });
        let held_run_end = turn.await.ok().flatten();
        let accepted_rows = shared
            .accepted_prefix
            .load(std::sync::atomic::Ordering::SeqCst);
        // The emit path is joined: a stale parked partial must not
        // surface after the settle events.
        coalescer.close();
        flusher.abort();
        if let Some(frame) = held_run_end {
            self.emit_turn_event(frame);
        }

        let more_queued = self.settle_idle(settle_engine.as_ref(), lane, items, accepted_rows);
        self.push_roster_delta();
        self.close_run_boundary(&shared, more_queued);
        let snapshot = {
            let core = self.core.lock().unwrap();
            Self::snapshot_from(&core)
        };
        // The settle checkpoint: the idle flip precedes it, so an unclean
        // kill from here on must NOT read as interrupted work; undelivered
        // lanes stay busy (admitted work a revive must redeliver).
        checkpoint_queue_recovery(
            &self.recovery,
            &self.core,
            QueueCheckpoint::Settle {
                operation: "turn_end",
            },
        );
        let session_path = {
            let core = self.core.lock().unwrap();
            core.store.as_ref().map(|store| store.path.clone())
        };
        if let Some(path) = session_path {
            let _ =
                tokio::task::spawn_blocking(move || std::fs::File::open(&path)?.sync_all()).await;
        }
        emit_action_update_raw(&self.core, &self.events, &snapshot);
        self.idle_notify.notify_waiters();
        for admission_id in settled_admissions {
            self.prompt_admissions.clear(&admission_id);
        }
        // The turn is fully unwound: the waiting prompt now resolves, so
        // a client's next request always observes the idle session.
        let settled_outcome = shared.turn_outcome.lock().unwrap().take();
        if let Some(result) = settled_outcome {
            for done in items_done {
                let _ = done.send(result.clone());
            }
        }
        self.spawn_compact_auto_refine(review_engine, review_session_id);
    }

    /// The prompt for one delivery: the first item, the rest of the batch as
    /// co-delivered rows.
    fn prompt_request(first: &QueuedItem, batched: &[QueuedItem], lane: Lane) -> PromptRequest {
        PromptRequest {
            batch: batched
                .iter()
                .map(|item| crate::engine::PromptBatchRow {
                    text: item.message.clone(),
                    images: item.images.clone(),
                })
                .collect(),
            message: first.message.clone(),
            images: first.images.clone(),
            source: "user".to_string(),
            agent_message_id: None,
            custom_message: first.custom_message.clone(),
            // The lane the item rode is the sender's intent: a steering
            // item interrupts a busy agent, a follow-up item queues at
            // its boundary — the admission queues (never rejects) either.
            streaming_behavior: Some(match lane {
                Lane::Steering => bh_core::session_engine::StreamingBehavior::Steer,
                Lane::FollowUp => bh_core::session_engine::StreamingBehavior::FollowUp,
            }),
        }
    }

    /// Flip the session idle once the turn joined; returns whether work is
    /// queued behind it.
    fn settle_idle(
        &self,
        engine: &dyn SessionEngine,
        lane: Lane,
        items: Vec<QueuedItem>,
        accepted_rows: usize,
    ) -> bool {
        let mut core = self.core.lock().unwrap();
        // A shutdown never loses admitted input: the batch items whose
        // transcript row never persisted exist nowhere else, so they
        // return to the front of their lane, in order.
        if core.shutdown_requested && !core.turn_cancelled {
            let lane_items = match lane {
                Lane::Steering => &mut core.steering,
                Lane::FollowUp => &mut core.follow_up,
            };
            for item in items
                .into_iter()
                .skip(accepted_rows)
                .rev()
                .filter(|item| item.queue_key.as_deref() != Some(INBOX_LOW_PIGGYBACK_QUEUE_KEY))
            {
                lane_items.push_front(item);
            }
        }
        let more_queued = !core.steering.is_empty() || !core.follow_up.is_empty();
        // Publish the note clear and idle transition atomically to
        // roster readers, which capture core then the engine note.
        // An abort-gated run may emit no later event to repair a
        // roster push that observes idle with its old note.
        // AgentEnd may have retained the note for work withdrawn before
        // this settle. Recheck the lanes even when that frame was observed.
        if !more_queued {
            engine.clear_progress_note();
        }
        if let Err(error) = core.settle_compaction_clock() {
            eprintln!("bh-daemon: compaction clock checkpoint failed: {error:#}");
        }
        core.busy = false;
        core.active_action = None;
        core.running_admission_ids.clear();
        more_queued
    }

    /// Close the wire's last `agent_start` and report the run's end to the
    /// pane reporter when the engine's own `agent_end` did not.
    fn close_run_boundary(&self, shared: &TurnSettleState, more_queued: bool) {
        // The fallback `agent_end` closes the last `agent_start` on the wire
        // when no engine `agent_end` did: session commands, pre-model
        // failures, the admission consult's pre-run abort (no run
        // registered), and a run a compaction or tree move detached (its
        // frames were swallowed above) — also a later retried or continued
        // run of the same delivery. The engine's per-run frames (one per
        // agent run — the TS `agent_end` `messages` payload) are the real
        // frames.
        if shared.run_open.load(std::sync::atomic::Ordering::SeqCst) {
            self.emit_turn_event(json!({ "type": "agent_end" }));
        }
        {
            // The settle's boundary state: the run's own `agent_end`
            // already reported (inside the emit closure) — the pane
            // flag, not the engine's sight flag, so an `agent_end` the
            // abort gate swallowed still settles here too; a run that
            // ended without one reports here — the TS fallback arm.
            // This includes the aborted settle: the run's `agent_start`
            // already flipped the pane working, so suppressing the end
            // would strand the pane working forever (the wire emit's
            // abort-gate suppression is about the TUI's frames, not the
            // pane). A failed run (Done(Err) with no `agent_end`) parks
            // its error in the settle cell and blocks like the TS
            // error-hold arm instead of reporting a false idle.
            // `core.busy` flipped to false above; queued lanes still
            // holding items keep the settle debounced so the next pickup
            // cancels the idle flip.
            let error_hold = shared.herdr_settle_error.lock().unwrap().take();
            if !shared
                .herdr_run_end
                .load(std::sync::atomic::Ordering::SeqCst)
            {
                self.herdr
                    .lock()
                    .unwrap()
                    .run_ended(error_hold, more_queued);
            }
        }
    }

    /// The compact-trigger review services off the settle as a background
    /// round: the queued next prompt's admission never waits on it.
    fn spawn_compact_auto_refine(&self, engine: Arc<dyn SessionEngine>, review_session_id: String) {
        let core = Arc::clone(&self.core);
        let events = self.events.clone();
        tokio::spawn(async move {
            // The round takes the engine's session mutex on the blocking
            // pool, never on this async task: a `blocking_lock` from the
            // runtime thread deadlocks.
            let refined = tokio::task::spawn_blocking(move || {
                bh_core::session_engine::compaction_trace::trace(
                    "autorefine.review_started",
                    &serde_json::Value::Null,
                );
                let outcome = engine.consume_compact_auto_refine();
                bh_core::session_engine::compaction_trace::trace(
                    "autorefine.review_done",
                    &serde_json::json!({ "ran": outcome.is_ok() }),
                );
                outcome
            })
            .await
            .unwrap_or_else(|error| Err(anyhow::anyhow!("auto-refinement task failed: {error}")));
            match refined {
                Ok(Some(result)) => {
                    // The outcome row and the model-facing notice (when edits
                    // applied) persist like the `/refine` command's rows, fenced on
                    // the serviced session.
                    for row in crate::worker::refinement_result_rows(&result) {
                        emit_refinement_row(&core, &events, &review_session_id, &row);
                    }
                    emit_refinement_event_for_session(
                        &core,
                        &events,
                        &review_session_id,
                        crate::worker::refine_complete_event(&result),
                    );
                }
                Ok(None) => {}
                Err(error) => {
                    eprintln!("bh-daemon: auto-refinement after compaction failed: {error:#}");
                    emit_refinement_event_for_session(
                        &core,
                        &events,
                        &review_session_id,
                        json!({ "type": "refine_failed", "error": format!("{error:#}") }),
                    );
                }
            }
        });
    }

    fn snapshot_from(core: &SessionCore) -> SessionActionSnapshot {
        session_snapshot(core)
    }

    fn emit_turn_event(&self, event: Value) {
        emit_worker_event_with(&self.core, &self.events, event);
    }
}

pub(super) async fn route_provider_block(
    link: std::sync::Arc<crate::supervisor_link::SupervisorLink>,
    core: Arc<Mutex<SessionCore>>,
    events: Arc<EventPump>,
    source_active_session_id: String,
    target: Option<String>,
    diagnostic: String,
) {
    let (generation, source) = {
        let core = core.lock().unwrap();
        let store = core.store.as_ref();
        (
            core.generation.clone(),
            json!({
                "activeSessionId": source_active_session_id.clone(),
                "sessionId": store.map(crate::session_store::SessionFile::session_id),
                "sessionName": store.and_then(crate::session_store::SessionFile::session_name),
                "sessionFile": store.map(|store| store.path.to_string_lossy().into_owned()),
                "cwd": core.cwd.clone(),
            }),
        )
    };
    let report = json!({
        "type": "provider-rejection-report",
        "diagnostic": diagnostic,
        "sourceSession": source,
        "notice": "The provider declined a step without supplying a usable reason. This may be a false positive and is not, by itself, evidence that the originating task is disallowed.",
        "requestedAction": "Review this report independently. Use the source session identity to inspect its saved context if needed; do not retry the rejected request verbatim.",
    });
    let result = match target.as_deref() {
        Some(target) if target != source_active_session_id => {
            link.request_success(
                json!({
                    "type": "send_message",
                    "targetActiveSessionId": target,
                    "message": serde_json::to_string_pretty(&report).unwrap_or_else(|_| report.to_string()),
                    "fromActiveSessionId": source_active_session_id,
                    "agentOrigin": true,
                }),
                std::time::Duration::from_secs(30),
            )
            .await
            .map(|_| format!("Provider rejection report delivered to session {target}."))
        }
        Some(_) => Err(anyhow::anyhow!(
            "Provider rejection report was not delivered because the configured target is this session."
        )),
        None => Err(anyhow::anyhow!(
            "Provider rejection report was not delivered because no target session is configured."
        )),
    };
    let (content, severity) = match result {
        Ok(message) => (message, "info"),
        Err(error) => (format!("{error:#}"), "error"),
    };
    let row = json!({
        "role": "custom",
        "customType": "provider-block-route-status",
        "content": content,
        "display": true,
        "timestamp": crate::util::now_ms(),
        "details": {
            "severity": severity,
            "targetSession": target,
        },
    });
    let mut core = core.lock().unwrap();
    if core.generation != generation {
        return;
    }
    persist_custom_row(&mut core, &row);
    super::broadcast_custom_row_locked(&mut core, &events, &row);
}
