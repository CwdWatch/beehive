//! The engine-event sink of one delivered turn: abort gating, durable rows,
//! pane-reporter boundaries, wire frames and their ordered broadcast.
use super::{
    json, persist_custom_row, session_snapshot, AssistantSnapshot, EngineEvent, EventPump,
    SessionActionSnapshot, SessionCore, SessionEngine, TurnSettle, Value,
    ABORTED_TURN_SETTLE_ERROR,
};

use super::turn::route_provider_block;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

/// State the turn's settle code reads after the sink has finished.
pub(super) struct TurnSettleState {
    /// Whether the last `agent_start` on the wire is still unclosed: the
    /// delivery's own opens it, an engine `agent_start` that passes the
    /// abort gate re-opens it, an engine `agent_end` that passes closes it.
    pub(super) run_open: AtomicBool,
    /// The pane reporter's settle hold: a run that FAILED without the
    /// engine's `agent_end` (a provider error before any terminal
    /// assistant row) still parks its error here, so the settle's
    /// fallback report can block the pane with the message instead
    /// of a false idle.
    pub(super) herdr_settle_error: Mutex<Option<String>>,
    /// Whether the PANE REPORTER already received this run's end: set only
    /// where `run_ended` is actually called (a later run of the same turn
    /// re-opens it, so it is not the wire flag above).
    pub(super) herdr_run_end: AtomicBool,
    /// The accepted prefix must survive an engine panic after persistence.
    pub(super) accepted_prefix: AtomicUsize,
    pub(super) turn_outcome: Mutex<Option<TurnSettle>>,
}

impl TurnSettleState {
    pub(super) fn new() -> Self {
        Self {
            run_open: AtomicBool::new(true),
            herdr_settle_error: Mutex::new(None),
            herdr_run_end: AtomicBool::new(false),
            accepted_prefix: AtomicUsize::new(0),
            turn_outcome: Mutex::new(None),
        }
    }
}

/// Where a provider-block route request is forwarded.
pub(super) struct ProviderRoute {
    pub(super) runtime: tokio::runtime::Handle,
    pub(super) link: Arc<crate::supervisor_link::SupervisorLink>,
    pub(super) source: String,
}

pub(super) struct TurnEventSink {
    pub(super) core: Arc<Mutex<SessionCore>>,
    pub(super) events: Arc<EventPump>,
    pub(super) engine: Arc<dyn SessionEngine>,
    pub(super) herdr: Arc<Mutex<crate::herdr::HerdrReporter>>,
    pub(super) coalescer: Arc<crate::streaming::TurnStreamCoalescer>,
    pub(super) shared: Arc<TurnSettleState>,
    pub(super) route: ProviderRoute,
    pub(super) agent_dir: std::path::PathBuf,
    pub(super) batch_len: usize,
    /// Restored next-turn rows are PREFIX rows: the "Starting" row drops at
    /// the accepted row.
    pub(super) emitting_prefix_rows: bool,
    /// The engine's own terminal `turn_end` frame keeps the trailing `Done`
    /// fallback silent.
    pub(super) engine_turn_ended: bool,
    /// The picked batch's accepted rows (primary, then one per batched item)
    /// that passed the abort gate and persisted.
    pub(super) accepted_rows: usize,
    pub(super) active_running: bool,
    /// The outcome row names the last `auto_retry_start` error on success
    /// too: one row replaces TS's per-attempt error rows (operator ruling
    /// 2026-09-23).
    pub(super) last_retry_error: Option<String>,
    /// A failed run's `agent_end` frame, held for the frame after it.
    pub(super) held_run_end: Option<Value>,
}

impl TurnEventSink {
    /// Handle one engine event; `false` stops the engine's emission.
    pub(super) fn emit(&mut self, mut event: EngineEvent) -> bool {
        if let EngineEvent::ProviderBlockRoute { target, diagnostic } = &event {
            self.route_provider_block(target.clone(), diagnostic.clone());
            return true;
        }
        // A cancelled turn stops consuming its own events, except the frames
        // TS still broadcasts for an interrupted turn: aborted row/tool settle
        // frames and the trailing `Done` (a dropped Done hung `prompt_and_wait`
        // forever).
        if matches!(event, EngineEvent::TurnEnd { .. }) {
            self.engine_turn_ended = true;
        }
        let aborted_row = is_aborted_row(&event);
        let abort_settle = is_abort_settle(&event);
        let core = Arc::clone(&self.core);
        let mut core = core.lock().unwrap();
        let more_queued = self.note_run_end_and_turn_done(&core, &event);
        if core.abort_requested
            && !matches!(
                &event,
                EngineEvent::ModelChange(_) | EngineEvent::Compaction { .. }
            )
            && (core.suppress_aborted_row || !(abort_settle || aborted_row))
        {
            return false;
        }
        self.track_run_boundaries(&event, more_queued);
        self.repin_compaction_boundary(&core, &mut event);
        if !persist_engine_event(&mut core, &event) {
            return false;
        }
        let action_frame = self.flip_action_phase(&mut core, &event);
        let done_result = Self::settle_of(&mut core, &event);
        // The retry loop decides only after a failed run ended, so that
        // run's `agent_end` goes out after the next event's frames (or at
        // the join): a client sees the pending retry (`auto_retry_start`)
        // before the end of the attempt it retries.
        let failed_run_end = matches!(
            &event,
            EngineEvent::AgentEnd { messages, aborted: false }
                if crate::herdr::error_hold_message(messages).is_some()
        );
        let Some(frames) = self.event_frames(&mut core, event) else {
            return false;
        };
        self.broadcast_frames(core, frames, action_frame, failed_run_end);
        // The waiting response must observe the frames' sequences and
        // resolves only after the idle flip.
        if let Some(result) = done_result {
            *self.shared.turn_outcome.lock().unwrap() = Some(result);
        }
        true
    }

    fn route_provider_block(&self, target: Option<String>, diagnostic: String) {
        let link = Arc::clone(&self.route.link);
        let core = Arc::clone(&self.core);
        let events = Arc::clone(&self.events);
        let source = self.route.source.clone();
        self.route.runtime.spawn(async move {
            route_provider_block(link, core, events, source, target, diagnostic).await;
        });
    }

    /// The run's TRUE end (an `agent_end` with no queued work taking the next
    /// turn) keys both the note clear here and the pane's idle debounce. An
    /// internal boundary that hands the next turn to queued work (the async
    /// bash completion that cut this run) keeps the note for the work
    /// continuing in the next delivery. Clear before the frame: its roster
    /// flush must not publish the stale note. The turn boundary also releases
    /// RLM child prompt tasks waiting on it, also when the abort gate swallows
    /// the frame. Returns whether more work is queued behind an `agent_end`.
    fn note_run_end_and_turn_done(&self, core: &SessionCore, event: &EngineEvent) -> bool {
        let agent_end = matches!(event, EngineEvent::AgentEnd { .. });
        let more_queued = agent_end && (!core.steering.is_empty() || !core.follow_up.is_empty());
        if agent_end && !more_queued {
            self.engine.clear_progress_note();
        }
        if matches!(event, EngineEvent::Done(_) | EngineEvent::DoneAborted) {
            self.engine.on_turn_done();
        }
        more_queued
    }

    /// The wire flag and the pane reporter's engine boundaries (the TS
    /// `agent_start` / `agent_end` hooks and the auto-retry hold): a run start
    /// or a retry keeps the pane working, and the run's end settles it. An
    /// error end holds working through the retry grace first, a queued-work
    /// end debounces the idle. A run whose `agent_end` the abort gate
    /// swallowed never reaches here, so the pane keeps its last state exactly
    /// like the TS detached run.
    fn track_run_boundaries(&self, event: &EngineEvent, more_queued: bool) {
        match event {
            EngineEvent::AgentStart => self.shared.run_open.store(true, Ordering::SeqCst),
            EngineEvent::AgentEnd { .. } => self.shared.run_open.store(false, Ordering::SeqCst),
            _ => {}
        }
        match event {
            EngineEvent::AgentStart => {
                self.herdr.lock().unwrap().run_started();
                // A later run in the same turn (the retry, the continuation)
                // re-opens its own end: the settle fallback keys on the flag,
                // so a run start must clear it or an end-swallowed abort of
                // the LATER run would skip the settle and strand the pane
                // working.
                self.shared.herdr_run_end.store(false, Ordering::SeqCst);
            }
            EngineEvent::AgentEnd { messages, .. } => {
                self.herdr
                    .lock()
                    .unwrap()
                    .run_ended(crate::herdr::error_hold_message(messages), more_queued);
                self.shared.herdr_run_end.store(true, Ordering::SeqCst);
            }
            EngineEvent::AutoRetryStart { .. } => {
                self.herdr.lock().unwrap().retry_started();
                // The retry re-runs the turn body: its end (when the abort
                // gate lets it through) re-sets the flag; clearing here lets a
                // swallowed retry end still settle at the turn's close.
                self.shared.herdr_run_end.store(false, Ordering::SeqCst);
            }
            _ => {}
        }
    }
    /// The engine cuts its in-memory entries; its `firstKeptEntryId` never
    /// matches this store's file ids, so a verbatim copy retains nothing on
    /// the durable read. Re-pin the boundary to the durable cut (TS: one
    /// store, ids match by construction) before persist + broadcast.
    fn repin_compaction_boundary(&self, core: &SessionCore, event: &mut EngineEvent) {
        if let EngineEvent::Compaction {
            entry,
            event: payload,
        } = event
        {
            if !entry.is_null() {
                let repin_started = std::time::Instant::now();
                let durable_entries = core
                    .store
                    .as_ref()
                    .and_then(|store| store.branch().len().checked_sub(1))
                    .unwrap_or(0);
                if let Some(id) = core.store.as_ref().and_then(|store| {
                    store
                        .durable_first_kept_entry_id(keep_recent_tokens(&core.cwd, &self.agent_dir))
                }) {
                    entry["firstKeptEntryId"] = json!(id);
                    if let Some(result) = payload.get_mut("result").and_then(Value::as_object_mut) {
                        result.insert("firstKeptEntryId".to_string(), json!(id));
                    }
                }
                bh_core::session_engine::compaction_trace::trace(
                    "emit.compaction_repin",
                    &serde_json::json!({
                        "durableEntries": durable_entries,
                        "micros": repin_started.elapsed().as_micros(),
                    }),
                );
            }
        }
    }

    /// The `committing`/`running` transitions ride the events that mark the moments.
    fn flip_action_phase(
        &mut self,
        core: &mut SessionCore,
        event: &EngineEvent,
    ) -> Option<SessionActionSnapshot> {
        let mut action_frame: Option<SessionActionSnapshot> = None;
        if !self.emitting_prefix_rows
            && self.accepted_rows < self.batch_len
            && matches!(
                event,
                EngineEvent::UserMessage(_) | EngineEvent::CustomMessage(_)
            )
        {
            self.accepted_rows += 1;
            self.shared
                .accepted_prefix
                .store(self.accepted_rows, Ordering::SeqCst);
            if self.accepted_rows == 1 {
                if let Some(active) = core.active_action.as_mut() {
                    active.phase = "committing".to_string();
                }
                action_frame = Some(session_snapshot(core));
            }
        } else if !self.active_running
            && matches!(
                event,
                EngineEvent::AssistantUpdate { .. } | EngineEvent::AssistantMessage(_)
            )
        {
            self.active_running = true;
            if let Some(active) = core.active_action.as_mut() {
                active.phase = "running".to_string();
            }
            action_frame = Some(session_snapshot(core));
        }
        action_frame
    }

    /// The settle a terminal event carries, recorded for the waiting prompt.
    fn settle_of(core: &mut SessionCore, event: &EngineEvent) -> Option<TurnSettle> {
        match event {
            EngineEvent::Done(result) => {
                if result.is_ok() {
                    core.turn_completed = true;
                }
                bh_core::session_engine::compaction_trace::trace(
                    "turn.done_emitted",
                    &serde_json::json!({
                        "ok": matches!(result, Ok(())),
                    }),
                );
                Some(match result {
                    Ok(()) => TurnSettle::Completed,
                    Err(error) => TurnSettle::Failed(error.clone()),
                })
            }
            // The aborted settle carries its classification
            // structurally, not through the error text.
            EngineEvent::DoneAborted => Some(TurnSettle::Aborted),
            _ => None,
        }
    }

    /// One event may map to several wire frames (a custom row is a
    /// `message_start` + `message_end` pair); `None` once the turn joined.
    fn event_frames(&mut self, core: &mut SessionCore, event: EngineEvent) -> Option<Vec<Value>> {
        // One event may map to several wire frames (a custom row
        // is a `message_start` + `message_end` pair).
        let frames: Vec<Value> = match event {
            EngineEvent::UserMessage(message) => {
                vec![
                    json!({ "type": "message_start", "message": message }),
                    json!({ "type": "message_end", "message": message }),
                ]
            }
            EngineEvent::AssistantUpdate {
                message,
                stream_event,
            } => {
                let stream_kind = stream_event
                    .as_ref()
                    .and_then(|event| event.get("type"))
                    .and_then(Value::as_str);
                let starts_message = stream_kind == Some("start");
                // A block-end event settles the parked delta run, so it travels
                // direct (flushing the parked update first, in order).
                let settles_run = matches!(
                    stream_kind,
                    Some("text_end" | "thinking_end" | "toolcall_end")
                );
                if !starts_message && !settles_run {
                    // Streaming updates park in the coalescer; `park_update` only
                    // returns false after the turn joined, which cannot race this closure.
                    if let Some(value) = message.clone().into_wire() {
                        let mut event = json!({
                            "type": "message_update",
                            "message": value,
                        });
                        if let Some(stream_event) = &stream_event {
                            event["assistantMessageEvent"] = stream_event.clone();
                        }
                        append_event_log(&[event]);
                    }
                    let sequence = core.next_event_sequence();
                    let delta = stream_event
                        .as_ref()
                        .and_then(|event| event.get("delta"))
                        .and_then(Value::as_str)
                        .unwrap_or_default();
                    if !self.coalescer.park_update(
                        message,
                        stream_kind.unwrap_or_default(),
                        delta,
                        sequence,
                    ) {
                        return None;
                    }
                    Vec::new()
                } else {
                    match message.into_wire() {
                        Some(value) => {
                            let mut event = json!({
                                "type": if starts_message { "message_start" } else { "message_update" },
                                "message": value,
                            });
                            if let Some(stream_event) = stream_event {
                                event["assistantMessageEvent"] = stream_event;
                            }
                            vec![event]
                        }
                        // Unreachable for streamed partials; a
                        // failed conversion frames nothing.
                        None => Vec::new(),
                    }
                }
            }
            EngineEvent::AssistantMessage(message) => {
                vec![json!({ "type": "message_end", "message": message })]
            }
            EngineEvent::ToolExecutionStart {
                tool_call_id,
                tool_name,
                args,
            } => vec![json!({
                "type": "tool_execution_start",
                "toolCallId": tool_call_id,
                "toolName": tool_name,
                "args": args,
            })],
            EngineEvent::ToolExecutionUpdate {
                tool_call_id,
                partial_result,
            } => vec![json!({
                "type": "tool_execution_update",
                "toolCallId": tool_call_id,
                "partialResult": partial_result,
            })],
            EngineEvent::ToolExecutionEnd {
                tool_call_id,
                result,
                is_error,
            } => vec![json!({
                "type": "tool_execution_end",
                "toolCallId": tool_call_id,
                "result": result,
                "isError": is_error,
            })],
            EngineEvent::ToolResultMessage(message) | EngineEvent::CustomMessage(message) => vec![
                json!({ "type": "message_start", "message": message }),
                json!({ "type": "message_end", "message": message }),
            ],
            EngineEvent::CompactionStart { event } | EngineEvent::Compaction { event, .. } => {
                vec![event]
            }
            EngineEvent::GoalUpdate { goal } => vec![json!({
                "type": "goal_update",
                "goal": goal,
            })],
            EngineEvent::RefineComplete { result } => vec![json!({
                "type": "refine_complete",
                "result": result,
            })],
            EngineEvent::RefineFailed { error } => vec![json!({
                "type": "refine_failed",
                "error": error,
            })],
            // The loop's run-boundary frames (TS `agent_start`/
            // `agent_end`): the run's whole message set rides
            // `agent_end` (one frame per agent run — retried and
            // continued runs included); the rows themselves
            // already went out through their own events, so no
            // persist here. A run ending under an abort carries the
            // marker: between steps and tools the abort keeps the
            // original `toolUse` turn_end, so the marker is the one
            // wire fact that separates the aborted settle from a
            // normal one.
            EngineEvent::AgentStart => vec![json!({ "type": "agent_start" })],
            EngineEvent::AgentEnd { messages, aborted } => {
                let mut frame = json!({
                    "type": "agent_end",
                    "messages": messages,
                });
                if aborted {
                    frame["aborted"] = json!(true);
                }
                vec![frame]
            }
            // Turn-boundary frames: the terminal message and tool
            // results ride `turn_end`; no persist here.
            EngineEvent::TurnStart => vec![json!({ "type": "turn_start" })],
            EngineEvent::TurnEnd {
                message,
                tool_results,
            } => vec![json!({
                "type": "turn_end",
                "message": message,
                "toolResults": tool_results,
            })],
            // The fallback terminal frame, silent once the
            // engine's own frame covered the run.
            EngineEvent::Done(Ok(())) if !self.engine_turn_ended => {
                vec![json!({ "type": "turn_end" })]
            }
            EngineEvent::Done(Err(error)) if !self.engine_turn_ended => {
                self.shared
                    .herdr_settle_error
                    .lock()
                    .unwrap()
                    .replace(error.clone());
                vec![json!({ "type": "turn_end", "error": error })]
            }
            EngineEvent::DoneAborted if !self.engine_turn_ended => vec![json!({
                "type": "turn_end",
                "error": ABORTED_TURN_SETTLE_ERROR,
                "aborted": true,
            })],
            EngineEvent::ModelChange(_)
            | EngineEvent::ProviderBlockRoute { .. }
            | EngineEvent::Done(Ok(()) | Err(_))
            | EngineEvent::DoneAborted => Vec::new(),
            EngineEvent::AutoRetryStart {
                attempt,
                max_attempts,
                delay_ms,
                error_message,
                reason,
            } => {
                self.last_retry_error = Some(error_message.clone());
                let event =
                    auto_retry_start_event(attempt, max_attempts, delay_ms, &error_message, reason);
                vec![event]
            }
            EngineEvent::AutoRetryEnd {
                aborted,
                success,
                attempt,
                final_error,
                restored_model,
            } => {
                let event = auto_retry_end_event(
                    aborted,
                    success,
                    attempt,
                    final_error.as_deref(),
                    restored_model,
                );
                // The episode's ONE durable outcome row (operator ruling
                // 2026-09-23), instead of one error row per failed attempt.
                let error = final_error
                    .or_else(|| self.last_retry_error.take())
                    .unwrap_or_else(|| "Unknown error".to_string());
                self.last_retry_error = None;
                let outcome =
                    bh_core::session_engine::messages::create_provider_retry_outcome_message(
                        success, attempt, &error,
                    );
                let outcome = crate::session_commands::custom_message_value(&outcome);
                if outcome.is_object() {
                    persist_custom_row(core, &outcome);
                }
                vec![
                    event,
                    json!({ "type": "message_start", "message": outcome }),
                    json!({ "type": "message_end", "message": outcome }),
                ]
            }
        };
        Some(frames)
    }

    fn broadcast_frames(
        &mut self,
        mut core: std::sync::MutexGuard<'_, SessionCore>,
        mut frames: Vec<Value>,
        action_frame: Option<SessionActionSnapshot>,
        failed_run_end: bool,
    ) {
        // The phase flip's queue-update frame rides the same batch,
        // after the row frames it follows; an unchanged projection
        // stays silent.
        if let Some(snapshot) = action_frame {
            if core.last_action_snapshot.as_ref() != Some(&snapshot) {
                core.last_action_snapshot = Some(snapshot.clone());
                frames.push(json!({
                    "type": "session_action_update",
                    "actions": snapshot,
                }));
            }
        }
        if !frames.is_empty() {
            frames.extend(self.held_run_end.take());
        }
        if failed_run_end {
            self.held_run_end = frames
                .iter()
                .position(|frame| frame["type"] == "agent_end")
                .map(|index| frames.remove(index));
        }
        append_event_log(&frames);
        let mut direct_payloads: Vec<Vec<u8>> = Vec::new();
        for event_json in frames {
            direct_payloads.push(core.session_event_payload(event_json));
        }
        // Direct frames go out while their sequence still owns the
        // store lock, so another row cannot overtake them.
        // Flush the parked update first; pure updates stay parked.
        if !direct_payloads.is_empty() {
            self.coalescer.send_direct(&direct_payloads, &self.events);
        }
        drop(core);
    }
}

/// Rows the abort gate lets through: a row, tool settle or retry end that
/// reports the aborted run.
fn is_aborted_row(event: &EngineEvent) -> bool {
    matches!(
        event,
        EngineEvent::AssistantMessage(message)
            | EngineEvent::AssistantUpdate { message: AssistantSnapshot::Wire(message), .. }
            | EngineEvent::TurnEnd { message, .. }
            if message.get("stopReason").and_then(Value::as_str) == Some("aborted")
    ) || matches!(
        event,
        EngineEvent::AssistantUpdate { message: AssistantSnapshot::Loop(message), .. }
            if matches!(
                &**message,
                bh_agent::types::AgentMessage::Standard(bh_agent::types::Message::Assistant(
                    assistant,
                )) if assistant.stop_reason == bh_agent::types::StopReason::Aborted
            )
    ) || matches!(
        event,
        EngineEvent::AgentEnd { messages, .. }
            if messages.iter().any(|message| {
                message.get("stopReason").and_then(Value::as_str) == Some("aborted")
            })
    ) || matches!(event, EngineEvent::AutoRetryEnd { aborted: true, .. })
}

fn is_abort_settle(event: &EngineEvent) -> bool {
    matches!(
        event,
        EngineEvent::ModelChange(_)
            | EngineEvent::ToolExecutionEnd { .. }
            | EngineEvent::ToolResultMessage(_)
            | EngineEvent::TurnEnd { .. }
            | EngineEvent::AgentEnd { .. }
            | EngineEvent::Done(_)
            | EngineEvent::DoneAborted
    )
}

/// The durable mirror of one engine event; `false` when a model change
/// failed to persist.
fn persist_engine_event(core: &mut SessionCore, event: &EngineEvent) -> bool {
    match event {
        EngineEvent::ModelChange(change) => {
            if let Some(Err(error)) = core.store.as_mut().map(|store| {
                store.persist_entry(
                    "model_change",
                    json!({
                        "provider": change.provider, "modelId": change.model_id,
                    }),
                )
            }) {
                eprintln!("bh-daemon: model-change persistence failed: {error:#}");
                return false;
            }
        }
        // A `message` entry per row (TS's appendMessage path).
        EngineEvent::UserMessage(message)
        | EngineEvent::AssistantMessage(message)
        | EngineEvent::ToolResultMessage(message) => {
            if let Some(store) = core.store.as_mut() {
                let _ = store.persist_entry("message", json!({ "message": message }));
            }
        }
        // The in-flight tool-call set, updated under the same core lock
        // the frames sequence under: the roster feed never reads a
        // half-applied transition. The session's tool counter bumps
        // with the same set, so the summary a roster push composes
        // from this event already carries it.
        EngineEvent::ToolExecutionStart { tool_call_id, .. } => {
            core.running_tool_calls.insert(tool_call_id.clone());
            core.tool_use_count += 1;
        }
        EngineEvent::ToolExecutionEnd { tool_call_id, .. } => {
            core.running_tool_calls.remove(tool_call_id);
        }
        EngineEvent::CustomMessage(message) => {
            persist_custom_row(core, message);
        }
        EngineEvent::Compaction { entry, .. } => {
            // A skipped compaction carries a null entry: publish
            // it without resetting the working-runtime epoch.
            if !entry.is_null() {
                let epoch = if let Some(store) = core.store.as_mut() {
                    let persist_started = std::time::Instant::now();
                    let persisted = store.persist_entry("compaction", entry.clone());
                    bh_core::session_engine::compaction_trace::trace(
                        "emit.compaction_persist",
                        &serde_json::json!({
                            "micros": persist_started.elapsed().as_micros(),
                        }),
                    );
                    match persisted {
                        Ok(id) => Some(id),
                        Err(error) => {
                            eprintln!(
                                "bh-daemon: automatic compaction persistence failed: {error:#}"
                            );
                            None
                        }
                    }
                } else {
                    None
                };
                core.reset_compaction_clock(epoch);
            }
        }
        // The durable mirror of a goal-state change: each row is the new state.
        EngineEvent::GoalUpdate { goal } => {
            core.persist_goal_state(&goal);
        }
        _ => {}
    }
    true
}

/// The `auto_retry_start` wire frame; a failover retry names its backup model.
fn auto_retry_start_event(
    attempt: u32,
    max_attempts: u32,
    delay_ms: u64,
    error_message: &str,
    reason: bh_core::session_engine::auto_retry::RetryStartReason,
) -> Value {
    let mut event = json!({
        "type": "auto_retry_start",
        "attempt": attempt,
        "maxAttempts": max_attempts,
        "delayMs": delay_ms,
        "errorMessage": error_message,
    });
    match reason {
        bh_core::session_engine::auto_retry::RetryStartReason::Quick => {}
        bh_core::session_engine::auto_retry::RetryStartReason::Backup { backup_model } => {
            event["reason"] = json!("backup");
            event["backupModel"] = json!(backup_model);
        }
    }
    event
}

/// The `auto_retry_end` wire frame; optional fields appear only when set.
fn auto_retry_end_event(
    aborted: bool,
    success: bool,
    attempt: u32,
    final_error: Option<&str>,
    restored_model: Option<String>,
) -> Value {
    let mut event = json!({
        "type": "auto_retry_end",
        "success": success,
        "attempt": attempt,
    });
    if aborted {
        event["aborted"] = json!(true);
    }
    if let Some(final_error) = final_error {
        event["finalError"] = json!(final_error);
    }
    if let Some(restored_model) = restored_model {
        event["restoredModel"] = json!(restored_model);
    }
    event
}

/// Verification seam: append the emitted session events to the file named by
/// `PA_DAEMON_EVENT_LOG`, for harness debugging.
fn append_event_log(frames: &[Value]) {
    use std::io::Write;
    let Some(path) = std::env::var_os("PA_DAEMON_EVENT_LOG") else {
        return;
    };
    if let Ok(mut file) = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)
    {
        for frame in frames {
            let _ = writeln!(file, "{frame}");
        }
    }
}

/// The compaction cut budget the engine ran with: the durable boundary
/// re-cut in the turn callback must pin the same cut.
fn keep_recent_tokens(cwd: &str, agent_dir: &std::path::Path) -> u64 {
    bh_core::settings::SettingsManager::create(cwd, agent_dir)
        .settings()
        .compaction
        .clone()
        .unwrap_or_default()
        .keep_recent_tokens
        .unwrap_or(bh_core::session_engine::compaction::DEFAULT_KEEP_RECENT_TOKENS)
}
