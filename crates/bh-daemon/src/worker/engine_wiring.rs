//! The worker's wiring of its agent engine: the queue-admission seams, the
//! event sinks and the kernel-notice sinks the engine calls back into.
use super::{
    admit_autonomous_follow_up, admit_goal_follow_up, admit_inbox_notice, admit_kernel_notice,
    checkpoint_queue_recovery, clear_withdrawn_progress_note, emit_worker_event_with,
    is_goal_context_item, json, refinement, withdraw_bash_completion_notice, Arc, CoreUsageStore,
    EventPump, Lane, Mutex, Notify, QueueCheckpoint, SessionCore, SessionEngine,
    WorkerRecoveryJournal, AUTONOMOUS_QUEUE_KEY,
};
use crate::agent_engine::AgentSessionEngine;

/// The shared worker state the engine's callbacks capture.
pub(super) struct EngineWiring<'a> {
    pub(super) core: &'a Arc<Mutex<SessionCore>>,
    pub(super) events: &'a Arc<EventPump>,
    pub(super) work_notify: &'a Arc<Notify>,
    pub(super) recovery: &'a Arc<Mutex<Option<WorkerRecoveryJournal>>>,
    pub(super) scheduled: &'a Arc<crate::scheduled_jobs::ScheduledJobs>,
    pub(super) inbox_arrivals: &'a bh_core::session_engine::inbox::InboxArrivals,
    pub(super) agent_dir: &'a std::path::Path,
}

/// Install every seam the worker owns on its freshly built engine.
pub(super) fn wire_agent_engine(concrete: &Arc<AgentSessionEngine>, wiring: &EngineWiring<'_>) {
    wire_queue_admission(concrete, wiring);
    wire_event_sinks(concrete, wiring);
    wire_kernel_notices(concrete, wiring);
}

/// The in-run autonomous continuation seam and the goal continuation seam (TS `getContinuationMessages`): the worker owns the queue and gates, the engine owns the mint.
fn wire_queue_admission(concrete: &Arc<AgentSessionEngine>, wiring: &EngineWiring<'_>) {
    let EngineWiring {
        core,
        events,
        work_notify,
        recovery,
        ..
    } = *wiring;
    // The in-run autonomous continuation seam: the hook holds
    // itself weakly through the registered arc.
    concrete.register_arc();
    concrete.set_rlm_usage_store(std::sync::Arc::new(CoreUsageStore(Arc::clone(core))));
    let sink_core = Arc::clone(core);
    let sink_notify = Arc::clone(work_notify);
    let autonomous_sink: crate::agent_engine::AutonomousAdmission = {
        let sink_core = Arc::clone(&sink_core);
        let sink_notify = Arc::clone(&sink_notify);
        let sink_recovery = Arc::clone(recovery);
        std::sync::Arc::new(move |text| {
            admit_autonomous_follow_up(&sink_recovery, &sink_core, &sink_notify, text);
        })
    };
    concrete.set_autonomous_admission(autonomous_sink);
    let purge_core = Arc::clone(core);
    let purge_recovery = Arc::clone(recovery);
    let purge_engine = Arc::downgrade(concrete);
    let autonomous_purge: std::sync::Arc<dyn Fn() + Send + Sync> = std::sync::Arc::new(move || {
        {
            let mut core = purge_core.lock().unwrap();
            core.follow_up
                .retain(|item| item.queue_key.as_deref() != Some(AUTONOMOUS_QUEUE_KEY));
            core.steering
                .retain(|item| item.queue_key.as_deref() != Some(AUTONOMOUS_QUEUE_KEY));
            if let Some(engine) = purge_engine.upgrade() {
                clear_withdrawn_progress_note(&core, engine.as_ref());
            }
        }
        // The withdraw settles the rows: dropping the last
        // queued row must not leave busy=true promising a
        // revive (mid-turn stays busy until its own `turn_end`).
        checkpoint_queue_recovery(
            &purge_recovery,
            &purge_core,
            QueueCheckpoint::Settle {
                operation: "queue_purged",
            },
        );
    });
    concrete.set_autonomous_queue_purge(autonomous_purge);
    let probe_core = Arc::clone(core);
    let probe: crate::engine::SessionInputProbe = Arc::new(move || {
        let core = probe_core.lock().unwrap();
        core.queued_input_suspended || !core.steering.is_empty() || !core.follow_up.is_empty()
    });
    let sink_core = Arc::clone(core);
    let sink_events = events.clone();
    let sink_notify = Arc::clone(work_notify);
    let sink_recovery = Arc::clone(recovery);
    // Weak engine reference: the engine holds this sink, so a
    // strong one would pin it forever.
    let sink_engine = std::sync::Arc::downgrade(concrete);
    let sink: crate::engine::GoalAdmissionSink = Arc::new(move |work| {
        // The item's OWN pending handle, cloned before the
        // admission: the release touches exactly this mint's
        // guard, never the mutable mirror a rebuilt core re-swaps.
        let pending_handle = match &work {
            crate::engine::GoalTurnEndWork::Continuation(item)
            | crate::engine::GoalTurnEndWork::BudgetLimitSteer(item) => item.pending_handle.clone(),
        };
        admit_goal_follow_up(&sink_recovery, &sink_core, &sink_events, &sink_notify, work);
        if sink_engine.upgrade().is_none() {
            return;
        }
        // The queue admitted the minted continuation: the guard
        // releases now, so the next boundary may mint again.
        AgentSessionEngine::release_goal_continuation_handle(pending_handle.as_ref());
    });
    // TS `_clearQueuedGoalContexts`: withdraw queued minted
    // goal-context turns.
    let purge_core = Arc::clone(core);
    let purge_recovery = Arc::clone(recovery);
    let purge_engine = Arc::downgrade(concrete);
    let queue_purge: std::sync::Arc<dyn Fn() + Send + Sync> = Arc::new(move || {
        {
            let mut core = purge_core.lock().unwrap();
            core.steering.retain(|item| !is_goal_context_item(item));
            core.follow_up.retain(|item| !is_goal_context_item(item));
            if let Some(engine) = purge_engine.upgrade() {
                clear_withdrawn_progress_note(&core, engine.as_ref());
            }
        }
        // Same settle as the autonomous withdraw: a pause/clear
        // cannot leave busy=true.
        checkpoint_queue_recovery(
            &purge_recovery,
            &purge_core,
            QueueCheckpoint::Settle {
                operation: "queue_purged",
            },
        );
    });
    concrete.set_goal_admission(probe, sink, queue_purge);
}

/// Late agent messages, the registered-jobs gate, compaction summary deltas, refinement completion and progress notes.
fn wire_event_sinks(concrete: &Arc<AgentSessionEngine>, wiring: &EngineWiring<'_>) {
    let EngineWiring {
        core,
        events,
        scheduled,
        ..
    } = *wiring;
    let late_core = Arc::clone(core);
    let late_events = Arc::clone(events);
    concrete.set_late_agent_message_sink(std::sync::Arc::new(move |tool_call_id, message| {
        let wire = bh_core::sent_agent_message_json(&message);
        emit_worker_event_with(
            &late_core,
            &late_events,
            serde_json::json!({
                "type": "ipython_sent_agent_message",
                "toolCallId": tool_call_id,
                "message": wire,
            }),
        );
    }));
    // The settled-child kernel release's registered-jobs gate
    // (TS #2483's `canPassivateSettledSession`
    // `hasRegisteredCronJob`): the release defers while this
    // session still owns an active or paused scheduled job
    // (a cron or heartbeat run must not lose its kernel).
    let jobs_core = Arc::clone(core);
    let jobs_store = std::sync::Arc::clone(scheduled.store());
    concrete.set_registered_jobs_probe(std::sync::Arc::new(move || {
        let active_session_id = {
            jobs_core
                .lock()
                .unwrap_or_else(std::sync::PoisonError::into_inner)
                .active_session_id
                .clone()
        };
        jobs_store.list().into_iter().any(|job| {
            job.active_session_id == active_session_id
                && matches!(
                    job.status,
                    bh_core::cron::JobStatus::Active | bh_core::cron::JobStatus::Paused
                )
        })
    }));
    // The live compaction summary-delta sink: every summarizer
    // text delta reaches clients as one ephemeral frame (never
    // persisted, never a roster trigger).
    let summary_core = Arc::clone(core);
    let summary_events = events.clone();
    let summary_sink: bh_core::session_engine::compaction_exec::SummaryDeltaSink =
        Arc::new(move |delta| {
            emit_worker_event_with(
                &summary_core,
                &summary_events,
                crate::compaction::compaction_summary_delta_event(delta),
            );
        });
    concrete.set_compaction_summary_sink(summary_sink);
    // The worker's refinement completion sink: the background
    // run's durable rows and completion events surface here,
    // generation-fenced, once the run settles.
    *concrete.refinement_completion_sink.lock().unwrap() = Some(refinement::completion_sink(
        Arc::clone(core),
        Arc::clone(events),
    ));
}

/// The kernel-notice wake seam (TS `_promptInjectedMessage` for `bash.completed` and `factory.progress`) and the inbox reminder.
fn wire_kernel_notices(concrete: &Arc<AgentSessionEngine>, wiring: &EngineWiring<'_>) {
    let EngineWiring {
        core,
        events,
        work_notify,
        recovery,
        inbox_arrivals,
        agent_dir,
        ..
    } = *wiring;
    // The kernel-notice wake seam (TS `_promptInjectedMessage`
    // for `bash.completed` and `factory.progress`): the handlers
    // validate, the sinks admit/withdraw through the queue lanes.
    // With the agent inbox enabled (default), the notice's message
    // lands in the session's durable inbox and ONE short steering
    // notice wakes instead of the full row.
    let notice_engine = std::sync::Arc::downgrade(concrete);
    let notice_core = Arc::clone(core);
    let notice_notify = Arc::clone(work_notify);
    let notice_recovery = Arc::clone(recovery);
    let notice_agent_dir = agent_dir.to_path_buf();
    // The coalescing batch the queued notice row covers (routing
    // state, reset when the row delivers or clears). The
    // consumed-bash withdrawal shares it: a collected handle
    // trims the same batch its arrival grew. The worker field
    // keeps the batch shared with the agent-message route too.
    let arrivals_for_sink = std::sync::Arc::clone(inbox_arrivals);
    let arrivals_for_consumed = std::sync::Arc::clone(&arrivals_for_sink);
    let notice_sink: crate::engine::KernelNoticeSink = Arc::new(move |notice| {
        let Some(engine) = notice_engine.upgrade() else {
            return;
        };
        if engine.session_is_closed() {
            return;
        }
        // Revalidated inside the admission's lock section: the
        // close paths mark the session BEFORE clearing the lanes.
        let closed = || engine.session_is_closed();
        if crate::agent_inbox::inbox_enabled(&engine.cwd(), &notice_agent_dir) {
            if let (Some(inbox), Some(fields)) = (
                engine.inbox(),
                bh_core::session_engine::inbox::inbox_notice_fields(&notice),
            ) {
                let admitted = admit_inbox_notice(
                    &notice_recovery,
                    &notice_core,
                    &notice_notify,
                    &inbox,
                    &arrivals_for_sink,
                    fields,
                    Lane::Steering,
                    closed,
                    |_, _| None,
                    Some(engine.as_ref()),
                );
                if admitted.is_ok() {
                    return;
                }
                // The store moved on between the capture and
                // the identity-checked push (a replacement
                // retired it): the notice must never vanish —
                // steer the full row like the inbox-off lane.
            }
        }
        admit_kernel_notice(
            &notice_recovery,
            &notice_core,
            &notice_notify,
            notice,
            closed,
        );
    });
    crate::agent_inbox::spawn_inbox_reminder(
        std::sync::Arc::downgrade(concrete),
        core,
        work_notify,
        recovery,
        agent_dir,
    );
    let withdraw_core = Arc::clone(core);
    let withdraw_recovery = Arc::clone(recovery);
    let withdraw_engine = Arc::downgrade(concrete);
    let consumed: crate::engine::BashConsumedSink = Arc::new(move |notice| {
        let engine = withdraw_engine.upgrade();
        // The consumed collection drains the pushed inbox
        // message too (the auto-read-on-collection parity):
        // a handle collected through its result leaves no
        // waiting bash-done.
        let inbox = engine.as_ref().and_then(|engine| engine.inbox());
        withdraw_bash_completion_notice(
            &withdraw_recovery,
            &withdraw_core,
            inbox.as_ref().map(|store| (store, &arrivals_for_consumed)),
            &notice,
            engine.as_deref().map(|engine| engine as &dyn SessionEngine),
        );
    });
    concrete.set_kernel_notice_sinks(notice_sink, consumed);
    // The accepted note frames as a session event on the pump.
    let note_core = Arc::clone(core);
    let note_events = events.clone();
    let note_emit: bh_core::session_engine::rlm_host::RlmProgressNoteEmit =
        Arc::new(move |message, timestamp| {
            emit_worker_event_with(
                &note_core,
                &note_events,
                json!({
                    "type": "rlm_progress_note",
                    "message": message,
                    "timestamp": timestamp,
                }),
            );
        });
    concrete.set_progress_note_emit(note_emit);
}
