//! The inbox routing's queue tests: an arrival lands one short steering
//! notice (the message in the durable store), busy-window arrivals
//! coalesce into one queued row, a delivered row frees the next batch,
//! and the periodic reminder repeats while the inbox stays unread.
use super::queue::{refresh_inbox_wake_rows, INBOX_ARRIVAL_QUEUE_KEY, INBOX_REMINDER_QUEUE_KEY};
use super::*;
use bh_core::session_engine::inbox::SessionInbox;

fn worker_with_journal() -> Arc<Worker> {
    let dir = std::env::temp_dir().join(format!("pa-worker-inbox-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&dir).unwrap();
    let config = WorkerConfig {
        socket_path: dir.join("worker.sock"),
        supervisor_socket_path: PathBuf::new(),
        token: "token".to_string(),
        worker_instance_id: String::new(),
        active_session_id: "target-session".to_string(),
        agent_dir: dir.join("agent"),
        recovery_journal_path: dir.join("recovery.jsonl"),
        telemetry_disabled: None,
        script: Some(json!({ "responses": ["ack"] })),
    };
    let worker = Arc::new(Worker::new(config, None));
    *worker.recovery.lock().unwrap() =
        Some(WorkerRecoveryJournal::open(&worker.config.recovery_journal_path).unwrap());
    worker
}

fn inbox_notice(class: &'static str, text: &str) -> bh_core::session_engine::inbox::InboxNotice {
    bh_core::session_engine::inbox::InboxNotice {
        class,
        sender: Some(format!("sender-{class}")),
        text: text.to_string(),
        meta: serde_json::json!({ "text": text }),
    }
}

fn priority_notice(priority: &str, text: &str) -> bh_core::session_engine::inbox::InboxNotice {
    bh_core::session_engine::inbox::InboxNotice {
        class: bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
        sender: Some("peer".to_string()),
        text: text.to_string(),
        meta: serde_json::json!({ "priority": priority }),
    }
}

/// One bash-done arrival with the meta the withdrawal matches (the
/// command's pid and command disambiguate the completion).
fn bash_done_notice(pid: u32, command: &str) -> bh_core::session_engine::inbox::InboxNotice {
    bh_core::session_engine::inbox::InboxNotice {
        class: bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
        sender: Some(command.to_string()),
        text: format!("[bash-done pid:{pid} exit:0]"),
        meta: serde_json::json!({ "pid": pid, "command": command, "exitCode": 0 }),
    }
}

/// One test's routing state: a journal-backed worker core plus a fresh
/// inbox store (the session dir the worker's journal lives under).
type InboxRoutingState = (
    Arc<Worker>,
    Arc<SessionInbox>,
    Arc<Mutex<Vec<bh_core::session_engine::inbox::InboxMessage>>>,
    Arc<Notify>,
);

fn routing_state() -> InboxRoutingState {
    let worker = worker_with_journal();
    let session_dir = worker
        .config
        .recovery_journal_path
        .parent()
        .unwrap()
        .to_path_buf();
    let notify = Arc::new(Notify::new());
    (
        worker,
        Arc::new(bh_core::session_engine::inbox::SessionInbox::open(Some(
            &session_dir,
        ))),
        Arc::new(Mutex::new(Vec::new())),
        notify,
    )
}

/// Admit a reminder as the idle-cycle tick does (a reminder never admits during a
/// turn), then restore the busy flag so the row sits queued behind the turn.
fn admit_reminder_while_idle(worker: &Worker, notify: &Arc<Notify>, inbox: &Arc<SessionInbox>) {
    let busy = std::mem::replace(&mut worker.core.lock().unwrap().busy, false);
    admit_inbox_reminder(
        &worker.recovery,
        &worker.core,
        notify,
        inbox,
        || false,
        None,
    );
    worker.core.lock().unwrap().busy = busy;
}

fn steering_rows(worker: &Worker) -> Vec<(String, Option<String>, bool)> {
    worker
        .core
        .lock()
        .unwrap()
        .steering
        .iter()
        .map(|item| {
            (
                item.message.clone(),
                item.preview.clone(),
                item.queue_visible,
            )
        })
        .collect()
}

/// An idle session's arrival: the message lands in the store, one
/// invisible injected notice row queues on the steering lane.
#[tokio::test]
async fn an_idle_arrival_queues_one_short_notice_and_keeps_the_message() {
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
            "[bash-done pid:4321 exit:0]",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1, "exactly one notice row: {rows:?}");
    let (message, preview, visible) = &rows[0];
    assert!(
        message.starts_with("[inbox ") && message.contains("1 new message (bash-done)"),
        "the short notice steers: {message}"
    );
    assert!(message.contains("rlm.inbox.read()"));
    assert!(message.contains("1 unread"));
    assert_eq!(preview.as_deref(), Some("Inbox: 1 new message (bash-done)"));
    assert!(!visible, "an idle wake is an invisible injected turn");
    let (queue_key, custom_message) = {
        let core = worker.core.lock().unwrap();
        let item = core.steering.front().expect("the notice row queued");
        (item.queue_key.clone(), item.custom_message.clone())
    };
    assert_eq!(
        queue_key.as_deref(),
        Some(INBOX_ARRIVAL_QUEUE_KEY),
        "the notice row carries the coalescing key: {queue_key:?}"
    );
    // THE CUSTOM TWIN: the notice rides as the inbox system's attributed
    // custom row — never a plain user message — its content the
    // model-visible notice text, byte-identical (the class the TUI renders
    // as its own row). Whole-object equality against the builder: every
    // field at once, no extra keys, the admission timestamp read back.
    let (_, expected_text) =
        bh_core::session_engine::inbox::arrival_notice(&arrivals.lock().unwrap(), 1);
    let row = custom_message
        .as_ref()
        .expect("the notice row carries its custom twin");
    let admitted_at = row["timestamp"]
        .as_u64()
        .expect("the twin carries the admission timestamp");
    assert_eq!(
        row,
        &bh_core::session_engine::inbox::create_inbox_notice_row(
            &expected_text,
            bh_types::inbox_notice::INBOX_NOTICE_CLASS_ARRIVAL,
            admitted_at,
        ),
        "the arrival twin is exactly the builder's row"
    );
    assert_eq!(
        message, &expected_text,
        "the turn's model-visible text is the notice text"
    );
    let (count, _, classes) = inbox.count();
    assert_eq!(count, 1);
    assert_eq!(
        classes[bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE],
        1
    );
    // The arrival is journal busy evidence.
    assert!(
        WorkerRecoveryJournal::read_interrupted(&worker.config.recovery_journal_path),
        "the notice admission is live work"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// Low agent traffic is durable but silent. A later ordinary notice is the
/// unrelated wake that coalesces the held message into its count.
#[tokio::test]
async fn low_waits_silently_until_an_unrelated_wake() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let admitted = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        priority_notice("low", "background result"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    assert!(admitted.is_ok());
    assert_eq!(inbox.count().0, 1, "the low message is durable");
    assert!(steering_rows(&worker).is_empty(), "low queues no wake");
    assert!(
        tokio::time::timeout(std::time::Duration::from_millis(1), notify.notified())
            .await
            .is_err(),
        "low does not notify the parked runner"
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    assert!(
        steering_rows(&worker).is_empty(),
        "low-only reminders stay silent"
    );

    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "job finished",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1);
    assert!(
        rows[0].0.contains("2 new messages") && rows[0].0.contains("1 agent-message, 1 bash-done"),
        "the unrelated wake covers the held low message: {rows:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A low-only batch can be attached to already-admitted ordinary turns
/// without waking the runner or consuming the unread inbox records.
#[tokio::test]
async fn unrelated_turns_carry_the_held_low_notice_while_it_is_unread() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        priority_notice("low", "background result"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let notice = take_held_low_notice(&inbox, TurnPolicy::Queued)
        .expect("the unrelated turn takes low mail");
    assert!(notice.message.contains("1 new message (agent-message)"));
    assert_eq!(
        notice.custom_message.as_ref().unwrap()["details"]["class"],
        bh_types::inbox_notice::INBOX_NOTICE_CLASS_ARRIVAL
    );
    assert_eq!(inbox.count().0, 1, "delivery is non-consuming");
    assert!(
        take_held_low_notice(&inbox, TurnPolicy::Queued).is_some(),
        "another unrelated turn may carry the unread low notice"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// Mixed priorities render only their own bodies. A durable high handoff
/// selectively removes high mail and preserves the lower-priority inbox and
/// its coalesced wake.
#[tokio::test]
async fn mixed_priorities_preview_and_force_only_their_own_bodies() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let low_body = "LOW-BODY";
    let default_body = "DEFAULT-BODY";
    let medium_body = format!("{}MEDIUM-TAIL", "m".repeat(240));
    for notice in [
        priority_notice("low", low_body),
        priority_notice("default", default_body),
        priority_notice("medium", &medium_body),
    ] {
        let _ = admit_inbox_notice(
            &worker.recovery,
            &worker.core,
            &notify,
            &inbox,
            &arrivals,
            notice,
            Lane::Steering,
            || false,
            |_, _| None,
            None,
        );
    }
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1);
    assert!(rows[0].0.contains("peer: m"));
    assert!(rows[0].0.contains('…') && !rows[0].0.contains("MEDIUM-TAIL"));
    assert!(!rows[0].0.contains(low_body) && !rows[0].0.contains(default_body));

    let high_body = format!("{}URGENT-END", "h".repeat(260));
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        priority_notice("high", &high_body),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    assert_eq!(inbox.count().0, 3, "only high mail leaves the inbox");
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 2, "the lower-priority wake is preserved");
    assert!(rows[0].0.contains(&high_body));
    assert!(
        !rows[0].0.contains(low_body)
            && !rows[0].0.contains(default_body)
            && !rows[0].0.contains(&medium_body),
        "the forced row contains only high bodies: {rows:?}"
    );
    assert!(
        rows[1].0.contains("peer: m")
            && !rows[1].0.contains(low_body)
            && !rows[1].0.contains(default_body)
            && !rows[1].0.contains("URGENT-END"),
        "the surviving wake keeps only the medium preview: {rows:?}"
    );
    let (durable, _, _) = super::queue::restore_queue_snapshot(
        worker.recovery.lock().unwrap().as_ref().unwrap(),
        "target-session",
    );
    assert_eq!(durable.len(), 2);
    assert!(durable[0].message.contains("URGENT-END"));
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A failed durable high handoff leaves every inbox record and the existing
/// coalesced wake intact; the high body falls back into that wake without
/// exposing lower-priority bodies.
#[tokio::test]
async fn a_failed_high_checkpoint_preserves_pending_mail_and_wakes() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        priority_notice("default", "DEFAULT-PRIVATE"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    std::fs::remove_file(&worker.config.recovery_journal_path).unwrap();
    std::fs::create_dir(&worker.config.recovery_journal_path).unwrap();

    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        priority_notice("high", "HIGH-VISIBLE"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    assert_eq!(inbox.count().0, 2, "checkpoint failure drains nothing");
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1, "the existing wake remains coalesced");
    assert!(rows[0].0.contains("HIGH-VISIBLE"));
    assert!(!rows[0].0.contains("DEFAULT-PRIVATE"));
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// Busy-window arrivals coalesce: while a notice row stays queued, a
/// later arrival replaces it with one row covering the whole batch.
#[tokio::test]
async fn busy_window_arrivals_coalesce_into_one_queued_row() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "first",
        ),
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
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "third",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1, "one coalesced row, not three: {rows:?}");
    let (message, _preview, visible) = &rows[0];
    assert!(visible, "a busy session keeps a visible queued row");
    assert!(
        message.contains("3 new messages")
            && message.contains("2 bash-done, 1 factory-progress")
            && message.contains("3 unread"),
        "the row covers the whole busy window: {message}"
    );
    assert_eq!(inbox.count().0, 3);
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A delivered notice row frees the batch: the next arrival starts a
/// fresh one instead of growing the old window.
#[tokio::test]
async fn a_delivered_row_starts_a_fresh_batch() {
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
            "first",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    // The delivery: the turn runner pops the row off the lane.
    let delivered = worker.core.lock().unwrap().steering.pop_front();
    assert!(delivered.is_some());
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
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1, "a fresh row queued: {rows:?}");
    let (message, _, _) = &rows[0];
    assert!(
        message.contains("1 new message (factory-progress)"),
        "the fresh batch names only the new arrival: {message}"
    );
    assert!(
        message.contains("2 unread"),
        "the total still counts every unread message: {message}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// The reminder: an empty inbox admits nothing, an unread inbox steers
/// one reminder row, and a later reminder replaces the queued one.
#[tokio::test]
async fn the_reminder_repeats_while_the_inbox_stays_unread() {
    let (worker, inbox, _arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    admit_reminder_while_idle(&worker, &notify, &inbox);
    assert!(
        steering_rows(&worker).is_empty(),
        "an empty inbox never reminds"
    );
    inbox.push(
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "waiting",
        ),
        1_000,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    admit_reminder_while_idle(&worker, &notify, &inbox);
    let rows = steering_rows(&worker);
    assert_eq!(rows.len(), 1, "one reminder row, replaced: {rows:?}");
    let (message, _, _) = &rows[0];
    assert!(
        message.starts_with("[inbox reminder] 1 message still waiting"),
        "the reminder repeats the waiting count: {message}"
    );
    assert!(message.contains("rlm.inbox.read()"));
    let (queue_key, custom_message) = {
        let core = worker.core.lock().unwrap();
        let item = core.steering.front().expect("the reminder row queued");
        (item.queue_key.clone(), item.custom_message.clone())
    };
    assert_eq!(
        queue_key.as_deref(),
        Some("inbox:reminder"),
        "the reminder carries its coalescing key: {queue_key:?}"
    );
    let row = custom_message
        .as_ref()
        .expect("the reminder row carries its custom twin");
    assert!(
        !message.contains(": waiting"),
        "default priority is a count-only reminder"
    );
    assert_eq!(row["content"], message.as_str());
    assert_eq!(row["details"]["class"], "reminder");
    // A running turn reads its own notices: the tick admits nothing.
    {
        let mut core = worker.core.lock().unwrap();
        core.steering.clear();
        core.busy = true;
    }
    admit_inbox_reminder(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        || false,
        None,
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "a busy session gets no reminder"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

mod child_and_capacity;
mod reminder;
mod withdrawal;

pub(in crate::worker) use withdrawal::pause_inbox_reminder_after_count;
