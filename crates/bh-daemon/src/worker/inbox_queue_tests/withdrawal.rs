use super::*;

/// A read that drains the store withdraws the queued wake rows AT THE
/// DRAIN (`rlm.inbox.read` fires the queue sweep inside the cell): the
/// arrival's turn read everything, so a reminder left behind the same
/// busy window carries a dead count and never wakes. An unread store
/// keeps the queued rows — the sweep is the emptied-store rule, never an
/// unconditional one — and the withdrawal checkpoints the lanes so the
/// swept rows cannot revive as interrupted work.
#[tokio::test]
async fn a_drained_read_withdraws_its_queued_wake_rows() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    assert_eq!(
        steering_rows(&worker).len(),
        2,
        "the arrival row and the reminder row queue behind the busy turn"
    );
    // The turn's cell called rlm.inbox.read(): the store drains and the
    // drain seam (the kernel host handler) fires the sweep.
    let drained = inbox.drain();
    assert_eq!(drained.len(), 1, "the read drained the waiting message");
    withdraw_drained_inbox_notice(
        &worker.recovery,
        &worker.core,
        &arrivals,
        &inbox,
        worker.engine.as_ref(),
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "the arrival row and the stale reminder both withdrew at the drain"
    );
    // The durable side: the recovery snapshot lost the swept rows while
    // the turn still runs (mid-turn the busy verdict stays true — the
    // turn IS live work — but a crash must revive no stale wake row).
    let (steering, follow_up, _) = WorkerRecoveryJournal::read_queue_snapshot(
        &worker.config.recovery_journal_path,
        "target-session",
    )
    .unwrap()
    .expect("the sweep checkpointed its snapshot");
    assert!(
        steering.is_empty() && follow_up.is_empty(),
        "the swept rows left the durable snapshot: {steering:?} {follow_up:?}"
    );
    // Control: an unread store keeps the queued rows — the sweep is the
    // emptied-store rule, never an unconditional one.
    inbox.push(
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "freshly waiting",
        ),
        bh_core::autonomous::now_millis(),
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    assert_eq!(
        steering_rows(&worker).len(),
        1,
        "the unread reminder row stays queued"
    );
    withdraw_drained_inbox_notice(
        &worker.recovery,
        &worker.core,
        &arrivals,
        &inbox,
        worker.engine.as_ref(),
    );
    assert_eq!(
        steering_rows(&worker).len(),
        1,
        "the sweep never withdraws an unread store's rows"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// THE DRAIN-WINDOW PIN: an arrival landing between the read's drain and
/// its sweep (the store drain runs outside the core lock, the sweep
/// takes it) refills the store — the sweep must never leave the queued
/// reminder at its pre-read count. The live count re-renders the queued
/// reminder row, its custom twin, and the durable snapshot (the
/// consumed-bash withdrawal's `count > 0` rule); the racing arrival's
/// own row stays queued.
#[tokio::test]
async fn a_refill_inside_the_drain_window_rerenders_the_queued_reminder() {
    const SENTINEL_TIMESTAMP: u64 = 1;
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "job one"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4322, "job two"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    // The busy cell's read drained the store; the queued reminder still
    // promises its pre-read count of two.
    let drained = inbox.drain();
    assert_eq!(drained.len(), 2, "the read drained both waiting messages");
    // A third completion lands inside the drain window — after the
    // drain, before the sweep — refilling the store.
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4323, "job three"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    // The queued reminder's twin keeps its identity across the re-render
    // (sender, class, timestamp — the re-render moves only its content).
    // Pin the timestamp half without racing the millisecond clock:
    // stamp a sentinel into the queued twin's timestamp BEFORE the
    // sweep, then expect the sentinel back — a rebuild with
    // `now_millis()` goes red deterministically (the class half pins
    // identically).
    {
        let mut guard = worker.core.lock().unwrap();
        let core = &mut *guard;
        let twin = core
            .steering
            .iter_mut()
            .chain(core.follow_up.iter_mut())
            .find(|item| item.queue_key.as_deref() == Some(INBOX_REMINDER_QUEUE_KEY))
            .and_then(|item| item.custom_message.as_mut())
            .expect("the queued reminder carries its custom twin");
        twin["timestamp"] = json!(SENTINEL_TIMESTAMP);
    }
    // The sweep: the live count re-renders the queued reminder.
    withdraw_drained_inbox_notice(
        &worker.recovery,
        &worker.core,
        &arrivals,
        &inbox,
        worker.engine.as_ref(),
    );
    {
        let core = worker.core.lock().unwrap();
        let reminder = core
            .steering
            .iter()
            .chain(core.follow_up.iter())
            .find(|item| item.queue_key.as_deref() == Some(INBOX_REMINDER_QUEUE_KEY))
            .expect("the re-rendered reminder row stays queued");
        assert!(
            reminder
                .message
                .starts_with("[inbox reminder] 1 message still waiting"),
            "the reminder re-rendered over the live count: {reminder:?}"
        );
        // The remaining machine notice keeps the default count-only mode.
        assert!(!reminder.message.contains("job three"));
        assert!(!reminder.message.contains("job one") && !reminder.message.contains("job two"));
        let row = reminder
            .custom_message
            .as_ref()
            .expect("the re-rendered reminder keeps its custom twin");
        assert_eq!(row["content"], reminder.message);
        assert_eq!(row["timestamp"], SENTINEL_TIMESTAMP);
        assert_eq!(row["details"]["class"], "reminder");
        assert_eq!(
            core.steering
                .iter()
                .chain(core.follow_up.iter())
                .filter(|item| item.queue_key.as_deref() == Some(INBOX_ARRIVAL_QUEUE_KEY))
                .count(),
            1,
            "the racing arrival's own row stays queued"
        );
    }
    // The re-render reached the recovery journal: a crash now revives
    // the live-count reminder, not the pre-read count.
    let (steering, follow_up, _) = WorkerRecoveryJournal::read_queue_snapshot(
        &worker.config.recovery_journal_path,
        "target-session",
    )
    .unwrap()
    .expect("the sweep checkpointed its snapshot");
    assert!(
        steering.iter().chain(follow_up.iter()).any(|record| record
            .message
            .starts_with("[inbox reminder] 1 message still waiting")),
        "the durable snapshot carries the re-rendered reminder: {steering:?} {follow_up:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

// The test-only scheduler gate inside the reminder admission's critical
// section, AFTER the count (`queue.rs` calls
// [`pause_inbox_reminder_after_count`] there): the reminder thread arms
// the gate and pauses — its count snapshotted, the core lock held —
// until the probe releases it. The gate changes no payload, count,
// lock, or state — it pins the admission's critical-section order
// against a concurrent drain.
thread_local! {
    static INBOX_REMINDER_CORE_LOCK_GATE:
        std::cell::RefCell<Option<(std::sync::mpsc::Sender<()>, std::sync::mpsc::Receiver<()>)>> =
        const { std::cell::RefCell::new(None) };
}

/// The armed thread asserts the core lock is held (the count ran inside
/// the critical section — any order that counts outside the lock fails
/// deterministically at the pause), signals the probe, then blocks at
/// the gate until the release (no gate armed: a plain no-op, the
/// ordinary admission).
pub(in crate::worker) fn pause_inbox_reminder_after_count(core: &Arc<Mutex<SessionCore>>) {
    INBOX_REMINDER_CORE_LOCK_GATE.with(|gate| {
        if let Some((observed, release)) = gate.borrow_mut().take() {
            assert!(
                core.try_lock().is_err(),
                "the reminder counts inside its core-lock critical section"
            );
            observed.send(()).expect("the probe observes the gate");
            release
                .recv_timeout(std::time::Duration::from_secs(10))
                .expect("the probe releases the gate");
        }
    });
}

/// THE SERIALIZATION PIN (the drain sweep's lock-order family): a
/// reminder paused INSIDE its admission critical section — the count
/// snapshotted, the core lock held — while a busy turn's cell drains
/// the inbox through the PRODUCTION `rlm.inbox.read` host handler must
/// never leave its row behind the drain's sweep. The count, the render,
/// and the push share the admission's one critical section: the resumed
/// reminder enqueued ahead of the parked sweep (its row drops with the
/// rest), and the gate's held-lock assert fails any order that counts
/// outside the lock. The live lanes AND the durable snapshot keep no
/// dead-count wake.
#[tokio::test]
async fn a_reminder_racing_a_drained_read_never_queues_a_dead_count() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "detached command"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    // The reminder thread arms the gate on its own thread, then admits:
    // it pauses inside the critical section, AFTER the count, holding
    // the core lock (the gate asserts it).
    let (observed_tx, observed_rx) = std::sync::mpsc::channel();
    let (release_tx, release_rx) = std::sync::mpsc::channel();
    let reminder = {
        let worker = Arc::clone(&worker);
        let inbox = Arc::clone(&inbox);
        let notify = Arc::clone(&notify);
        std::thread::spawn(move || {
            INBOX_REMINDER_CORE_LOCK_GATE.with(|gate| {
                *gate.borrow_mut() = Some((observed_tx, release_rx));
            });
            admit_reminder_while_idle(&worker, &notify, &inbox);
        })
    };
    observed_rx
        .recv_timeout(std::time::Duration::from_secs(10))
        .expect("the reminder paused after its count, the core lock held");
    // The busy cell's rlm.inbox.read on its own thread (its own
    // single-thread runtime): the production host handler drains the
    // store, then runs the installed read hook — the drain sweep — which
    // parks on the core lock the paused admission still holds.
    let mut handlers = bh_core::kernel::shared::HostRequestHandlers::default();
    let drained_worker = Arc::clone(&worker);
    let drained_arrivals = Arc::clone(&arrivals);
    inbox.set_read_hook(Arc::new(move |inbox| {
        withdraw_drained_inbox_notice(
            &drained_worker.recovery,
            &drained_worker.core,
            &drained_arrivals,
            inbox,
            drained_worker.engine.as_ref(),
        );
    }));
    bh_core::session_engine::inbox::register_inbox_host_handlers(&inbox, &mut handlers);
    let read = handlers
        .get(bh_core::session_engine::inbox::INBOX_READ_REQUEST_TYPE)
        .expect("the read host handler registered")
        .clone();
    let (read_reply_tx, read_reply_rx) = std::sync::mpsc::channel::<serde_json::Value>();
    let read_thread = std::thread::spawn(move || {
        let runtime = tokio::runtime::Builder::new_current_thread()
            .build()
            .expect("the read thread's runtime");
        let reply = runtime
            .block_on(async {
                read(bh_core::kernel::shared::HostRequestPayload { data: json!({}) }).await
            })
            .expect("the read answered");
        read_reply_tx.send(reply).expect("the read reply returns");
    });
    // The store drains under the paused admission; the parked sweep
    // cannot drop any queued row yet — it waits on the held lock.
    let mut store_drained = false;
    for _ in 0..2_000 {
        if inbox.count().0 == 0 {
            store_drained = true;
            break;
        }
        std::thread::sleep(std::time::Duration::from_millis(5));
    }
    assert!(
        store_drained,
        "the read drained the store under the paused admission"
    );
    // The paused reminder resumes: its count predates the drain, but its
    // push enqueued ahead of the parked sweep, which drops the row with
    // the rest — no dead count survives onto the emptied lanes.
    release_tx.send(()).expect("the probe releases the gate");
    let reply = read_reply_rx
        .recv_timeout(std::time::Duration::from_secs(10))
        .expect("the read finished once the admission released the lock");
    assert_eq!(
        reply["drainedCount"], 1,
        "the read drained the waiting message"
    );
    read_thread.join().expect("the read thread finished");
    reminder.join().expect("the reminder admission finished");
    assert!(
        steering_rows(&worker).is_empty(),
        "the resumed reminder never queues a dead count onto the emptied lanes"
    );
    let (steering, follow_up, _) = WorkerRecoveryJournal::read_queue_snapshot(
        &worker.config.recovery_journal_path,
        "target-session",
    )
    .unwrap()
    .expect("the sweep checkpointed its snapshot");
    assert!(
        steering.is_empty() && follow_up.is_empty(),
        "the durable snapshot keeps no dead-count wake: {steering:?} {follow_up:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// The collected-handle pin: the kernel read the finished command through
/// its handle (`bash.consumed`), so its withdrawal drains the pushed inbox
/// message without an explicit read — the count drops to zero — and an
/// emptied inbox drops every queued wake row (the arrival row and a stale
/// reminder both promised it).
#[tokio::test]
async fn a_collected_handle_drains_its_message_and_drops_the_queued_wake_rows() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    let rows = steering_rows(&worker);
    assert_eq!(
        rows.len(),
        2,
        "the arrival row and the reminder row both queue: {rows:?}"
    );
    withdraw_bash_completion_notice(
        &worker.recovery,
        &worker.core,
        Some((&inbox, &arrivals)),
        &crate::engine::BashConsumedNotice {
            pid: 4321,
            command: "sleep 1".to_string(),
        },
        None,
    );
    assert_eq!(
        inbox.count(),
        (0, None, std::collections::BTreeMap::new()),
        "the collection drained the message without a read"
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "the arrival row and the stale reminder both dropped"
    );
    // The sweep settled the busy evidence with the rows.
    assert!(
        !WorkerRecoveryJournal::read_interrupted(&worker.config.recovery_journal_path),
        "no queued row still promises a wake"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A withdrawal inside a covered batch re-renders the queued row over the
/// trimmed batch, re-renders a queued reminder with the live count, and
/// refreshes the recovery snapshot the revival replays.
#[tokio::test]
async fn a_withdrawal_inside_a_covered_batch_rerenders_the_queued_rows() {
    const SENTINEL_TIMESTAMP: u64 = 1;
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_FACTORY_PROGRESS,
            "second",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    // Each queued twin keeps its identity across the re-render (sender,
    // class, timestamp — the re-render moves only its content). Pin the
    // timestamp half without racing the millisecond clock: stamp one
    // sentinel into every queued inbox twin's timestamp BEFORE the
    // withdrawal, then expect the sentinel back — a rebuild with
    // `now_millis()` goes red deterministically (the class half pins
    // identically).
    {
        let mut guard = worker.core.lock().unwrap();
        let core = &mut *guard;
        for item in core.steering.iter_mut().chain(core.follow_up.iter_mut()) {
            if matches!(
                item.queue_key.as_deref(),
                Some(INBOX_ARRIVAL_QUEUE_KEY | INBOX_REMINDER_QUEUE_KEY)
            ) {
                let twin = item
                    .custom_message
                    .as_mut()
                    .expect("the queued inbox row carries its custom twin");
                twin["timestamp"] = json!(SENTINEL_TIMESTAMP);
            }
        }
    }
    withdraw_bash_completion_notice(
        &worker.recovery,
        &worker.core,
        Some((&inbox, &arrivals)),
        &crate::engine::BashConsumedNotice {
            pid: 4321,
            command: "sleep 1".to_string(),
        },
        None,
    );
    assert_eq!(inbox.count().0, 1, "the factory milestone still waits");
    let milestone = inbox
        .drain()
        .pop()
        .expect("the milestone survived the withdrawal");
    let rows = steering_rows(&worker);
    assert_eq!(
        rows.len(),
        2,
        "the arrival row and the reminder row: {rows:?}"
    );
    let (expected_preview, expected_text) =
        bh_core::session_engine::inbox::arrival_notice(std::slice::from_ref(&milestone), 1);
    assert_eq!(
        rows[0],
        (expected_text.clone(), Some(expected_preview), true),
        "the arrival row re-rendered over the trimmed batch"
    );
    assert!(
        rows[1]
            .0
            .starts_with("[inbox reminder] 1 message still waiting"),
        "the reminder re-rendered with the live count: {rows:?}"
    );
    // THE TWIN-SYNC PIN (the stale-twin trap): the re-render rewrote the
    // queued rows' texts, and every twin keeps its identity (sender,
    // class, timestamp — the sentinel stamped in BEFORE the withdrawal)
    // while its content moves with the row — whole-object equality
    // against the builder. A twin left at its pre-render content, or
    // one rebuilt with the other class or a fresh timestamp, fails
    // here.
    {
        let core = worker.core.lock().unwrap();
        for item in core.steering.iter().chain(core.follow_up.iter()) {
            let row = item
                .custom_message
                .as_ref()
                .expect("the re-rendered row keeps its custom twin");
            let key = item
                .queue_key
                .as_deref()
                .expect("the re-rendered rows keep their coalescing keys");
            let class = if key == INBOX_ARRIVAL_QUEUE_KEY {
                bh_types::inbox_notice::INBOX_NOTICE_CLASS_ARRIVAL
            } else if key == INBOX_REMINDER_QUEUE_KEY {
                bh_types::inbox_notice::INBOX_NOTICE_CLASS_REMINDER
            } else {
                panic!("the re-rendered rows keep their inbox keys: {key}")
            };
            assert_eq!(row["details"]["class"], class);
            assert_eq!(row["timestamp"], SENTINEL_TIMESTAMP);
            assert_eq!(row["content"], item.message);
            if key == INBOX_REMINDER_QUEUE_KEY {
                assert!(!item.message.contains("sender-factory-progress: second"));
            }
        }
    }
    // The re-render reached the recovery journal: a crash now revives
    // the re-rendered text and its twin, not the admission's.
    let (steering, _, _) = WorkerRecoveryJournal::read_queue_snapshot(
        &worker.config.recovery_journal_path,
        "target-session",
    )
    .unwrap()
    .expect("the withdrawal checkpointed its snapshot");
    assert!(
        steering.iter().any(|record| {
            record.message == expected_text
                && record
                    .custom_message
                    .as_ref()
                    .is_some_and(|row| row["content"] == serde_json::json!(record.message))
        }),
        "the revived row carries the re-rendered text and its twin: {steering:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A withdrawal reconciles the covered batch against the live waiting set:
/// ids a concurrent drain left behind must not stay advertised by the
/// re-rendered row (the single-id trim kept them). Mutation: retaining only
/// the withdrawn id keeps the ghost in the batch and both assertions go
/// red.
#[tokio::test]
async fn a_withdrawal_reconciles_the_batch_against_the_live_waiting_set() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let milestone = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_FACTORY_PROGRESS,
            "still waiting",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    assert!(milestone.is_ok(), "the milestone admitted");
    // A concurrent read drained another covered message: the batch holds
    // an id the store no longer waits on.
    arrivals
        .lock()
        .unwrap()
        .push(bh_core::session_engine::inbox::InboxMessage {
            id: "inbox-ghost".to_string(),
            class: bh_core::session_engine::inbox::INBOX_CLASS_FACTORY_PROGRESS.to_string(),
            arrived_at_ms: 5,
            sender: Some("gone".to_string()),
            text: "drained elsewhere".to_string(),
            meta: serde_json::Value::Null,
        });
    withdraw_bash_completion_notice(
        &worker.recovery,
        &worker.core,
        Some((&inbox, &arrivals)),
        &crate::engine::BashConsumedNotice {
            pid: 4321,
            command: "sleep 1".to_string(),
        },
        None,
    );
    let batch_ids: Vec<String> = arrivals
        .lock()
        .unwrap()
        .iter()
        .map(|message| message.id.clone())
        .collect();
    assert_eq!(
        batch_ids.len(),
        1,
        "the batch reconciled against the live waiting set: {batch_ids:?}"
    );
    assert!(
        !batch_ids.iter().any(|id| id == "inbox-ghost"),
        "the drained-elsewhere id left the batch: {batch_ids:?}"
    );
    let rows = steering_rows(&worker);
    assert!(
        rows.iter()
            .any(|(text, _, _)| text.contains("1 new message (factory-progress)")),
        "the re-rendered arrival row counts the live batch only: {rows:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A queued arrival row that covered only the withdrawn message drops its
/// now-empty wake while older waiting messages keep the reminder.
#[tokio::test]
async fn a_withdrawal_of_the_last_message_of_its_batch_drops_the_batches_row() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_FACTORY_PROGRESS,
            "still waiting",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    // The older message's row delivered; its message stays waiting.
    let delivered = worker.core.lock().unwrap().steering.pop_front();
    assert!(delivered.is_some());
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    assert_eq!(
        steering_rows(&worker).len(),
        1,
        "a fresh arrival row covers only the bash-done"
    );
    withdraw_bash_completion_notice(
        &worker.recovery,
        &worker.core,
        Some((&inbox, &arrivals)),
        &crate::engine::BashConsumedNotice {
            pid: 4321,
            command: "sleep 1".to_string(),
        },
        None,
    );
    assert_eq!(
        inbox.count().0,
        1,
        "the older factory milestone is still waiting"
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "the batch's row dropped with the collected message"
    );
    assert!(
        !WorkerRecoveryJournal::read_interrupted(&worker.config.recovery_journal_path),
        "the dropped row settled the busy evidence"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A collection whose captured store a replacement retired must not touch
/// the successor's rows: the withdrawal re-checks the store's identity
/// under the slot lock inside the core's critical section (the reminder's
/// pattern), so the retired store's ids never trim the successor's batch
/// or drop its wake rows. Mutation: reverting to the unvalidated capture
/// drops the successor's arrival row and trims its batch with the retired
/// store's waiting set (both pins go red).
#[tokio::test]
async fn a_withdrawal_from_a_replaced_store_leaves_the_successors_rows_alone() {
    let (worker, retired, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    // The retired store still holds the collected bash-done: the sink
    // captured it before the replacement retired the store.
    retired.push(bash_done_notice(4321, "sleep 1"), 1_000);
    // The successor session: its own store installed in the engine's
    // slot, its own arrival row and batch entries.
    let dir = tempfile::tempdir().unwrap();
    let engine = std::sync::Arc::new(
        AgentSessionEngine::new(AgentEngineConfig {
            cwd: dir.path().to_path_buf(),
            agent_dir: dir.path().join("agent"),
            provider: None,
            model: None,
            api_key: None,
            thinking: None,
            session_dir: None,
            session_file: None,
            faux_script: None,
            supervisor_link: None,
            telemetry_disabled: None,
            cron_store: None,
            queued_steering_probe: None,
        })
        .unwrap(),
    );
    let successor = Arc::new(SessionInbox::open(Some(&dir.path().join("successor"))));
    engine.set_inbox(std::sync::Arc::clone(&successor));
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &successor,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_FACTORY_PROGRESS,
            "successor milestone",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        Some(engine.as_ref()),
    );
    assert_eq!(
        steering_rows(&worker).len(),
        1,
        "the successor's arrival row queues"
    );
    // The consumed withdrawal fires with the RETIRED capture: the store a
    // replacement left behind, still holding its bash-done.
    withdraw_bash_completion_notice(
        &worker.recovery,
        &worker.core,
        Some((&retired, &arrivals)),
        &crate::engine::BashConsumedNotice {
            pid: 4321,
            command: "sleep 1".to_string(),
        },
        Some(engine.as_ref() as &dyn crate::engine::SessionEngine),
    );
    assert_eq!(
        steering_rows(&worker).len(),
        1,
        "the successor's arrival row survives the retired store's withdrawal"
    );
    let batch_ids = arrivals
        .lock()
        .unwrap()
        .iter()
        .map(|message| message.id.clone())
        .collect::<Vec<_>>();
    assert!(
        !batch_ids.is_empty(),
        "the successor's batch kept its entries: {batch_ids:?}"
    );
    let waiting = successor.waiting_ids();
    assert!(
        batch_ids.iter().all(|id| waiting.contains(id)),
        "the successor's batch still covers its waiting ids: {batch_ids:?}"
    );
    assert_eq!(
        retired.count().0,
        1,
        "the retired store keeps its own message (the withdrawal never touched it)"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A collection racing an arrival must not deadlock: the consumed
/// withdrawal and the arrival admission run on separate host-request
/// tasks, and the withdrawal takes the locks in the admission's order.
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn a_withdrawal_racing_an_arrival_settles_both() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    for i in 0..200u32 {
        let _ = admit_inbox_notice(
            &worker.recovery,
            &worker.core,
            &notify,
            &inbox,
            &arrivals,
            bash_done_notice(10_000 + i, "job a"),
            Lane::Steering,
            || false,
            |_, _| None,
            None,
        );
        let barrier = Arc::new(std::sync::Barrier::new(2));
        let (done_tx, done_rx) = std::sync::mpsc::channel::<()>();
        let admit = {
            let (worker, inbox, arrivals, notify, barrier, done_tx) = (
                Arc::clone(&worker),
                Arc::clone(&inbox),
                Arc::clone(&arrivals),
                Arc::clone(&notify),
                Arc::clone(&barrier),
                done_tx.clone(),
            );
            std::thread::spawn(move || {
                barrier.wait();
                let _ = admit_inbox_notice(
                    &worker.recovery,
                    &worker.core,
                    &notify,
                    &inbox,
                    &arrivals,
                    bash_done_notice(20_000 + i, "job b"),
                    Lane::Steering,
                    || false,
                    |_, _| None,
                    None,
                );
                let _ = done_tx.send(());
            })
        };
        let withdraw = {
            let (worker, inbox, arrivals, barrier, done_tx) = (
                Arc::clone(&worker),
                Arc::clone(&inbox),
                Arc::clone(&arrivals),
                Arc::clone(&barrier),
                done_tx,
            );
            std::thread::spawn(move || {
                barrier.wait();
                withdraw_bash_completion_notice(
                    &worker.recovery,
                    &worker.core,
                    Some((&inbox, &arrivals)),
                    &crate::engine::BashConsumedNotice {
                        pid: 10_000 + i,
                        command: "job a".to_string(),
                    },
                    None,
                );
                let _ = done_tx.send(());
            })
        };
        for _ in 0..2 {
            assert!(
                done_rx
                    .recv_timeout(std::time::Duration::from_secs(5))
                    .is_ok(),
                "iteration {i}: the admission and the withdrawal deadlocked"
            );
        }
        admit.join().unwrap();
        withdraw.join().unwrap();
    }
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A journal write failure names the memory-only degradation in the
/// notice text: the arrival row and the reminder both carry the clause,
/// and later successful appends never drop it while the failed records
/// still wait (the append-only journal re-persists only on a rewrite).
#[tokio::test]
async fn a_journal_failure_marks_the_notice_memory_only() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let journal = worker
        .config
        .recovery_journal_path
        .parent()
        .unwrap()
        .join(bh_core::session_engine::inbox::INBOX_JOURNAL_FILE);
    // A directory in the journal's place fails the append even when the
    // tests run as root (chmod alone does not).
    std::fs::remove_file(&journal).unwrap();
    std::fs::create_dir(&journal).unwrap();
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1);
    assert!(
        rows[0]
            .0
            .ends_with(bh_core::session_engine::inbox::INBOX_PERSISTENCE_ERROR_CLAUSE),
        "the arrival notice carries the clause: {rows:?}"
    );
    // The reminder wakes with the clause too.
    admit_reminder_while_idle(&worker, &notify, &inbox);
    let rows = steering_rows(&worker);
    assert_eq!(
        rows.len(),
        2,
        "the reminder row queues beside the arrival: {rows:?}"
    );
    assert!(
        rows[1]
            .0
            .ends_with(bh_core::session_engine::inbox::INBOX_PERSISTENCE_ERROR_CLAUSE),
        "the reminder carries the clause: {rows:?}"
    );
    // A healed journal keeps the clause: the failed records were never
    // re-persisted (the append-only journal only rewrites at open), so
    // the next notices must not silence the degradation their unread
    // rows were queued under.
    std::fs::remove_dir(&journal).unwrap();
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4322, "sleep 2"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    assert!(
        inbox.persistence_error().is_some(),
        "a healed journal keeps the degradation while its failed records wait"
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    let rows = steering_rows(&worker);
    assert_eq!(
        rows.len(),
        2,
        "one replaced arrival row and one replaced reminder row: {rows:?}"
    );
    for (message, _, _) in &rows {
        assert!(
            message.contains(bh_core::session_engine::inbox::INBOX_PERSISTENCE_ERROR_CLAUSE),
            "the healed journal's notices keep the clause: {rows:?}"
        );
    }
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// The withdrawal's re-renders keep the memory-only clause: a trimmed
/// batch's arrival row and a live-count reminder never lose the
/// degradation their rows were queued with (a re-render that rebuilt the
/// bare text would silence a failed journal's visibility).
#[tokio::test]
async fn a_withdrawals_rerender_keeps_the_persistence_error_clause() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let journal = worker
        .config
        .recovery_journal_path
        .parent()
        .unwrap()
        .join(bh_core::session_engine::inbox::INBOX_JOURNAL_FILE);
    // A directory in the journal's place fails the append even when the
    // tests run as root (chmod alone does not).
    std::fs::remove_file(&journal).unwrap();
    std::fs::create_dir(&journal).unwrap();
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        bash_done_notice(4321, "sleep 1"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_FACTORY_PROGRESS,
            "second",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    withdraw_bash_completion_notice(
        &worker.recovery,
        &worker.core,
        Some((&inbox, &arrivals)),
        &crate::engine::BashConsumedNotice {
            pid: 4321,
            command: "sleep 1".to_string(),
        },
        None,
    );
    let milestone = inbox
        .drain()
        .pop()
        .expect("the milestone survived the withdrawal");
    let rows = steering_rows(&worker);
    assert_eq!(
        rows.len(),
        2,
        "the re-rendered arrival row and reminder row: {rows:?}"
    );
    let (expected_preview, expected_text) =
        bh_core::session_engine::inbox::arrival_notice(std::slice::from_ref(&milestone), 1);
    let expected_text = inbox.with_persistence_error_clause(expected_text);
    assert_eq!(
        rows[0],
        (expected_text, Some(expected_preview), true),
        "the arrival row re-rendered over the trimmed batch with the clause"
    );
    assert!(
        rows[1]
            .0
            .starts_with("[inbox reminder] 1 message still waiting"),
        "the reminder re-rendered with the live count: {rows:?}"
    );
    for (message, _, _) in &rows {
        assert!(
            message.ends_with(bh_core::session_engine::inbox::INBOX_PERSISTENCE_ERROR_CLAUSE),
            "the re-rendered rows keep the memory-only clause: {rows:?}"
        );
    }
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A closed session drops the arrival's wake: no row, no crash, and the
/// store stays honest.
#[tokio::test]
async fn a_closed_session_refuses_the_arrival() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "late",
        ),
        Lane::Steering,
        || true,
        |_, _| None,
        None,
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "no row on a closed session"
    );
    assert_eq!(inbox.count().0, 0, "the message never entered the store");
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}
