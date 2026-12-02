use super::reminder::reminder_rows;
use super::*;

/// A worker over the faux engine (so the agent-message route has an
/// engine and a store) with its inbox attached; `created` is set
/// directly so no demand-seam build races the store install.
fn faux_worker_with_inbox() -> (Arc<Worker>, Arc<SessionInbox>, std::path::PathBuf) {
    let dir = std::env::temp_dir().join(format!("pa-worker-inbox-faux-{}", uuid::Uuid::new_v4()));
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
        script: Some(json!({ "engine": "faux", "responses": ["ack"] })),
    };
    let worker = Arc::new(Worker::new(config, None));
    *worker.recovery.lock().unwrap() =
        Some(WorkerRecoveryJournal::open(&worker.config.recovery_journal_path).unwrap());
    worker.core.lock().unwrap().created = true;
    let inbox = Arc::new(SessionInbox::open(Some(&dir)));
    worker
        .agent_engine
        .as_ref()
        .expect("the faux engine")
        .set_inbox(std::sync::Arc::clone(&inbox));
    (worker, inbox, dir)
}

/// The wrapped wire row of one child-status notice (the daemon's
/// reserved-kind delivery form).
fn child_notice_wire(message: bh_types::session::CustomMessage) -> (String, serde_json::Value) {
    let text = message.content.text();
    let wire = serde_json::to_value(bh_types::session::AgentMessage::Custom(message)).unwrap();
    (text, wire)
}

/// A minted child-status row routes into the durable inbox (the
/// agent-lifecycle class): the message waits with its sender, ONE
/// coalesced wake row replaces the loud full row, and the arrival is
/// journal busy evidence.
#[tokio::test]
async fn a_minted_child_notice_routes_into_the_inbox() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    let (text, wire) = child_notice_wire(
        bh_core::session_engine::rlm_notices::create_rlm_child_failure_message(
            "sub-9", "lane", "boom", 1_000,
        ),
    );
    let nonce = crate::child_status_notices::mint();
    let delivered = worker
        .dispatch(
            "follow_up",
            &json!({
                "message": text,
                "customMessage": wire,
                "rlmNoticeNonce": nonce,
            }),
        )
        .await;
    assert!(delivered.success, "the notice routes: {delivered:?}");
    assert_eq!(delivered.command, "follow_up");
    let (count, _, classes) = inbox.count();
    assert_eq!(count, 1, "the message waits in the durable store");
    assert_eq!(classes["child-failed"], 1);
    let messages = inbox.drain();
    assert_eq!(messages[0].sender.as_deref(), Some("lane"));
    assert!(messages[0].text.contains("[child-failed child:lane]"));
    assert_eq!(messages[0].meta["error"], "boom");
    // The loud full row never parked: one short coalesced wake rides the
    // requested lane, and the strip projection refreshed.
    let rows = steering_rows(&worker);
    assert!(
        rows.is_empty(),
        "the wake rides the follow-up lane: {rows:?}"
    );
    let follow_up: Vec<(String, Option<String>, Option<String>)> = worker
        .core
        .lock()
        .unwrap()
        .follow_up
        .iter()
        .map(|item| {
            (
                item.message.clone(),
                item.queue_key.clone(),
                item.custom_message
                    .as_ref()
                    .and_then(|row| row.get("customType"))
                    .and_then(serde_json::Value::as_str)
                    .map(str::to_string),
            )
        })
        .collect();
    assert_eq!(follow_up.len(), 1, "one coalesced wake row: {follow_up:?}");
    let (wake, queue_key, custom_type) = &follow_up[0];
    assert!(
        wake.contains("1 new message (child-failed)"),
        "the wake counts the class: {wake}"
    );
    assert_eq!(queue_key.as_deref(), Some(INBOX_ARRIVAL_QUEUE_KEY));
    assert_eq!(
        custom_type.as_deref(),
        Some(bh_types::inbox_notice::INBOX_NOTICE_CUSTOM_TYPE),
        "the wake carries its inbox-notice twin, never the full notice row: {follow_up:?}"
    );
    // The arrival is journal busy evidence like every inbox admission.
    assert!(
        WorkerRecoveryJournal::read_interrupted(&worker.config.recovery_journal_path),
        "the routed notice is live work"
    );
    let _ = std::fs::remove_dir_all(&dir);
}

/// `agentInbox.enabled: false` keeps the minted child-status row direct:
/// the full row parks on the follow-up lane and nothing lands in a store.
#[tokio::test]
async fn the_inbox_kill_switch_keeps_the_child_notice_row_direct() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    std::fs::create_dir_all(&worker.config.agent_dir).unwrap();
    std::fs::write(
        worker.config.agent_dir.join("settings.json"),
        json!({ "agentInbox": { "enabled": false } }).to_string(),
    )
    .unwrap();
    let (text, wire) = child_notice_wire(
        bh_core::session_engine::rlm_notices::create_rlm_child_terminal_notice(
            &bh_core::session_engine::rlm_notices::RlmChildTerminalNotice::CompletedWithoutReply {
                child_id: "sub-1".to_string(),
                session_name: "lane".to_string(),
                last_assistant_text_preview: None,
            },
            2_000,
        ),
    );
    let nonce = crate::child_status_notices::mint();
    let delivered = worker
        .dispatch(
            "follow_up",
            &json!({
                "message": text,
                "customMessage": wire,
                "rlmNoticeNonce": nonce,
            }),
        )
        .await;
    assert!(delivered.success, "the direct row parks: {delivered:?}");
    assert_eq!(inbox.count().0, 0, "the disabled inbox takes nothing");
    let core = worker.core.lock().unwrap();
    let parked = core.follow_up.front().expect("the full row parked");
    assert!(
        parked.custom_message.is_some(),
        "the direct route keeps the full row"
    );
    assert_eq!(parked.message, text);
    assert!(core.steering.is_empty());
    drop(core);
    let _ = std::fs::remove_dir_all(&dir);
}

/// A clear drops unread inbox-routed agent messages and the wake rows
/// that referred to them: an emptied inbox leaves no stale notice or
/// reminder, and the withdrawal replays across a reopen.
#[tokio::test]
async fn a_clear_drops_unread_agent_messages_and_their_wake_rows() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    // A busy-window delivery routes into the durable store and queues
    // ONE short notice; a reminder tick then queues the count row.
    worker.core.lock().unwrap().busy = true;
    let mut subscription = worker.events.subscribe();
    let delivered = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "peer note",
                "sender": { "activeSessionId": "peer-1", "sessionName": "peer" },
            }),
        )
        .await;
    assert!(delivered.success, "delivery failed: {delivered:?}");
    assert_eq!(inbox.count().0, 1, "the message waits in the store");
    // The delivery refreshes the queue-strip projection like the direct
    // route does: the queued notice lands as a session_action_update.
    let mut frames = Vec::new();
    while let Ok(frame) = subscription.try_recv() {
        if frame.outbound_type == "session_event" {
            if let Ok(outbound) = serde_json::from_slice::<serde_json::Value>(&frame.payload) {
                frames.push(outbound["event"].clone());
            }
        }
    }
    assert!(
        frames.iter().any(|event| {
            event.get("type").and_then(Value::as_str) == Some("session_action_update")
                && event.to_string().contains("Inbox:")
        }),
        "the queued notice reached the action projection: {frames:?}"
    );
    admit_reminder_while_idle(&worker, &worker.work_notify, &inbox);
    assert_eq!(reminder_rows(&worker), 1, "the reminder row queued");
    let cleared = worker.dispatch("agent_messages_clear", &json!({})).await;
    assert!(cleared.success, "clear failed: {cleared:?}");
    // The reply reports the withdrawn inbox prompt like the direct
    // route's marker rows (never an empty set over records it removed):
    // the wake row rode steering, so the prompt reports under steering.
    // Mutation: dropping the withdrawn-texts wiring returns the empty
    // shape while the removal assertions below still pass - exactly the
    // report-only regression the finding named.
    assert_eq!(
        cleared.data,
        Some(json!({ "steering": ["[agent-message from peer]\n\npeer note"], "followUp": [] })),
        "the clear reports the withdrawn inbox prompt"
    );
    assert_eq!(
        inbox.count().0,
        0,
        "the durable record leaves with the clear"
    );
    let rows = steering_rows(&worker);
    assert!(
        rows.is_empty(),
        "no stale wake row survives the emptied inbox: {rows:?}"
    );
    // The withdrawal replays: a reopened store stays empty.
    let reopened = SessionInbox::open(Some(&dir));
    assert_eq!(
        reopened.count(),
        (0, None, std::collections::BTreeMap::new())
    );
    let _ = std::fs::remove_dir_all(&dir);
}

/// A context advisory is durable inbox mail only: it creates no wake row, and
/// a full inbox refuses the next advisory rather than flushing into a paid turn.
#[tokio::test]
async fn context_advisory_never_wakes_or_flushes_a_full_inbox() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    let delivered = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "consider compacting",
                "sender": { "activeSessionId": "janitor-1" },
                "priority": "low",
                "inboxOnly": true,
            }),
        )
        .await;
    assert!(delivered.success, "{delivered:?}");
    assert_eq!(inbox.count().0, 1);
    assert!(steering_rows(&worker).is_empty());

    for index in 1..DEFAULT_AGENT_MESSAGE_MAX_PENDING_PER_SESSION {
        inbox.push(
            inbox_notice(
                bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                &format!("waiting {index}"),
            ),
            1_000 + index as u64,
        );
    }
    let refused = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "still consider compacting",
                "sender": { "activeSessionId": "janitor-1" },
                "priority": "low",
                "inboxOnly": true,
            }),
        )
        .await;
    assert!(!refused.success, "{refused:?}");
    assert_eq!(
        inbox.count().0,
        DEFAULT_AGENT_MESSAGE_MAX_PENDING_PER_SESSION
    );
    assert!(steering_rows(&worker).is_empty());
    let _ = std::fs::remove_dir_all(&dir);
}

/// A recovered full inbox must not strand the next sender.
#[tokio::test]
async fn a_full_agent_message_inbox_delivers_every_body_and_accepts_new_mail() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    for index in 0..DEFAULT_AGENT_MESSAGE_MAX_PENDING_PER_SESSION {
        inbox.push(
            inbox_notice(
                bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                &format!("waiting {index}"),
            ),
            1_000 + index as u64,
        );
    }
    let delivered = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "one too many",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(delivered.success, "{delivered:?}");
    let rows = steering_rows(&worker);
    let batch = &rows[0].0;
    for index in 0..DEFAULT_AGENT_MESSAGE_MAX_PENDING_PER_SESSION {
        assert!(batch
            .lines()
            .any(|line| line.ends_with(&format!(": waiting {index}"))));
    }
    assert_eq!(
        inbox.count().0,
        1,
        "new mail remains available for the next read"
    );
    let _ = std::fs::remove_dir_all(&dir);
}

/// A closed session takes a durable push with no wake row; a retired
/// session (no store) is refused instead of injecting a raw row.
#[tokio::test]
async fn a_closed_session_takes_the_durable_push_and_refuses_without_a_store() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    worker
        .agent_engine
        .as_ref()
        .expect("the faux engine")
        .mark_session_closed();
    let delivered = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "for the journal",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(
        delivered.success,
        "a closed session still takes the durable push: {delivered:?}"
    );
    assert_eq!(inbox.count().0, 1, "the message waits in the durable store");
    assert!(
        steering_rows(&worker).is_empty(),
        "no wake row for a closed session"
    );
    // The retired session (no store) refuses: no raw row lands.
    worker
        .agent_engine
        .as_ref()
        .expect("the faux engine")
        .clear_inbox();
    let refused = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "into the void",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(!refused.success, "the retired session refuses: {refused:?}");
    assert_eq!(
        refused.error.as_deref(),
        Some("Target session is closed"),
        "{refused:?}"
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "no raw row lands on a retiring session"
    );
    let _ = std::fs::remove_dir_all(&dir);
}

/// The closed-session append is atomic with the retire: the slot's own
/// mutex covers the identity re-check and the journal append, so a
/// retired store never takes an append that could race the replacement's
/// reopen and compaction of the same journal, and the sender's retry
/// lands in the replacement store. Mutation: dropping the identity check
/// lets the stale store take the append (both refusal pins go red).
#[tokio::test]
async fn a_retired_slot_refuses_the_closed_sessions_append_atomically() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    let engine = worker.agent_engine.as_ref().expect("the faux engine");
    // The live slot takes the closed session's durable push.
    assert!(
        engine
            .push_to_live_inbox(
                &inbox,
                inbox_notice(
                    bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                    "first",
                ),
                1_000,
            )
            .is_some(),
        "the live slot takes the durable push"
    );
    assert_eq!(inbox.count().0, 1);
    // The retire clears the slot: the stale store is refused — its append
    // would race the replacement's reopen of the same journal.
    engine.clear_inbox();
    assert!(
        engine
            .push_to_live_inbox(
                &inbox,
                inbox_notice(
                    bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                    "stale",
                ),
                2_000,
            )
            .is_none(),
        "the retired store never takes an append"
    );
    assert_eq!(inbox.count().0, 1, "the retired store stayed untouched");
    // The replacement store is the sender's retry target; the retired one
    // stays refused even after the slot moved on.
    let replacement = Arc::new(SessionInbox::open(Some(&dir.join("replacement"))));
    engine.set_inbox(std::sync::Arc::clone(&replacement));
    assert!(
        engine
            .push_to_live_inbox(
                &inbox,
                inbox_notice(
                    bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                    "still stale",
                ),
                3_000,
            )
            .is_none(),
        "the replaced-away store stays refused"
    );
    assert!(
        engine
            .push_to_live_inbox(
                &replacement,
                inbox_notice(
                    bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                    "retried",
                ),
                4_000,
            )
            .is_some(),
        "the replacement store takes the retry"
    );
    assert_eq!(replacement.count().0, 1);
    assert_eq!(inbox.count().0, 1, "the retired store stays untouched");
    let _ = std::fs::remove_dir_all(&dir);
}

/// An open-session delivery is atomic with the session swap too: a store
/// the `create` replacement already retired refuses the append instead of
/// accepting a notice the replacement session cannot read, and the wake
/// row never queues for the replacement. Mutation: dropping the identity
/// check lands the notice in the retired store (both pins red).
#[tokio::test]
async fn a_replaced_inbox_refuses_the_open_sessions_append() {
    let (worker, inbox, dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    let engine = worker.agent_engine.as_ref().expect("the faux engine");
    // The replacement installs the next session's store.
    let replacement = Arc::new(SessionInbox::open(Some(&dir.join("replacement"))));
    engine.set_inbox(std::sync::Arc::clone(&replacement));
    let refused = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &worker.work_notify,
        &inbox,
        &worker.inbox_arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
            "for the retired store",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        Some(engine.as_ref()),
    );
    assert_eq!(
        refused.as_ref().err().map(String::as_str),
        Some("Target session is closed"),
        "the retired store refuses the accepted delivery: {refused:?}"
    );
    assert_eq!(inbox.count().0, 0, "nothing landed in the retired store");
    assert_eq!(
        replacement.count().0,
        0,
        "nothing leaked into the replacement"
    );
    assert!(
        steering_rows(&worker).is_empty(),
        "no wake row queues for the replacement: {:?}",
        steering_rows(&worker)
    );
    let _ = std::fs::remove_dir_all(&dir);
}

/// A follow-up arrival never demotes a queued steering notice: the batch
/// keeps the most urgent lane it has already ridden.
#[tokio::test]
async fn a_follow_up_arrival_keeps_a_queued_steering_notice() {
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
            bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
            "second",
        ),
        Lane::FollowUp,
        || false,
        |_, _| None,
        None,
    );
    let core = worker.core.lock().unwrap();
    assert!(
        core.steering
            .iter()
            .any(|item| item.queue_key.as_deref() == Some(INBOX_ARRIVAL_QUEUE_KEY)),
        "the notice stays on the steering lane"
    );
    assert!(
        !core
            .follow_up
            .iter()
            .any(|item| item.queue_key.as_deref() == Some(INBOX_ARRIVAL_QUEUE_KEY)),
        "the follow-up arrival never demotes it"
    );
    drop(core);
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// The queued arrival row is daemon-owned: a raw `mutate_queued_message`
/// replace against it is refused (the row carries the custom twin, and
/// the strip — which walks only the user-typed rows — never offers it
/// for editing), so the row keeps its identity and the next arrival
/// coalesces into the one daemon-authored notice.
#[tokio::test]
async fn a_replace_of_an_arrival_row_is_refused_and_the_next_arrival_coalesces() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.core.lock().unwrap().created = true;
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
    // The queue strip addresses the row by its visible preview.
    let queued_preview = steering_rows(&worker)[0]
        .1
        .clone()
        .expect("the notice preview");
    let refused = worker
        .dispatch(
            "mutate_queued_message",
            &json!({
                "activeSessionId": "target-session",
                "lane": "steering",
                "index": 0,
                "expectedText": queued_preview,
                "mutation": { "type": "replace", "text": "user instruction" },
            }),
        )
        .await;
    assert!(refused.success, "the command itself answers: {refused:?}");
    assert_eq!(
        refused.data,
        Some(json!({ "status": "rejected" })),
        "the daemon refuses a replace of the twin-carrying arrival row: {refused:?}"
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
    let rows = steering_rows(&worker);
    assert_eq!(
        rows.len(),
        1,
        "the next arrival coalesces into the one daemon-authored row: {rows:?}"
    );
    assert!(
        rows.iter().all(|(text, _, _)| text.starts_with("[inbox ")
            && text.contains("2 new messages (1 bash-done, 1 factory-progress)")),
        "the row stays the coalesced notice, never a user instruction: {rows:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A queued notice row never consumes the a2a capacity: the bound counts
/// waiting inbox messages (and direct-route marker rows), not the one
/// coalesced wake row per batch.
#[tokio::test]
async fn a_queued_notice_row_does_not_consume_the_capacity() {
    let (worker, inbox, _dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let first = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "one",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(first.success, "the first delivery admits: {first:?}");
    assert_eq!(inbox.count().0, 1);
    for index in 1..DEFAULT_AGENT_MESSAGE_MAX_PENDING_PER_SESSION - 1 {
        inbox.push(
            inbox_notice(
                bh_core::session_engine::inbox::INBOX_CLASS_AGENT_MESSAGE,
                &format!("waiting {index}"),
            ),
            2_000 + index as u64,
        );
    }
    // 19 waiting messages + the queued notice row: the 20th delivery is
    // admitted and triggers direct full delivery, without waiting for message 21.
    let twentieth = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "twenty",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(
        twentieth.success,
        "the 20th delivery still admits: {twentieth:?}"
    );
    assert_eq!(inbox.count().0, 0);
    let (steering, _, _) = WorkerRecoveryJournal::read_queue_snapshot(
        &worker.config.recovery_journal_path,
        "target-session",
    )
    .unwrap()
    .unwrap();
    assert_eq!(steering.len(), 1);
    assert!(steering[0].message.contains("twenty"));
    assert_eq!(
        steering[0].custom_message.as_ref().unwrap()["content"],
        steering[0].message
    );
    let admitted = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "twenty-one",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(admitted.success, "{admitted:?}");
    assert_eq!(inbox.count().0, 1);
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// The wake-row refresh retracts the queued notice and reminder once the
/// store empties, and re-renders them over a surviving batch.
#[tokio::test]
async fn the_wake_row_refresh_follows_the_live_store() {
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
    admit_reminder_while_idle(&worker, &worker.work_notify, &inbox);
    // The coalesced arrival twin's admission identity: the re-render
    // below must move only its content, never re-mint the row.
    let admitted_at = {
        let core = worker.core.lock().unwrap();
        let item = core
            .steering
            .iter()
            .find(|item| item.queue_key.as_deref() == Some(INBOX_ARRIVAL_QUEUE_KEY))
            .expect("the coalesced arrival row");
        item.custom_message.as_ref().expect("the arrival twin")["timestamp"]
            .as_u64()
            .expect("the twin's admission timestamp")
    };
    // A targeted read takes the bash-done message: the batch trims and
    // both rows re-render over what is left.
    let taken = inbox.drain_matching(&bh_core::session_engine::inbox::InboxReadFilter {
        class: Some(bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE.to_string()),
        ..Default::default()
    });
    assert_eq!(taken.len(), 1);
    assert!(
        refresh_inbox_wake_rows(&worker.core, &arrivals, &inbox),
        "the partial drain re-render reports the change"
    );
    let rows = steering_rows(&worker);
    assert!(
        rows.iter().any(
            |(text, preview, _)| text.contains("1 new message (factory-progress)")
                && preview.as_deref() == Some("Inbox: 1 new message (factory-progress)")
        ),
        "the notice re-rendered over the surviving batch: {rows:?}"
    );
    // The COMPLETE twin re-rendered with the row (the re-render's whole
    // point: delivery reads the twin, so a stale custom row would hand
    // the model an old batch), while every identity field keeps the
    // admission — exactly the builder's row, content included.
    let (twin, row_message) = {
        let core = worker.core.lock().unwrap();
        let item = core
            .steering
            .iter()
            .find(|item| item.queue_key.as_deref() == Some(INBOX_ARRIVAL_QUEUE_KEY))
            .expect("the re-rendered arrival row");
        (
            item.custom_message.clone().expect("the arrival twin"),
            item.message.clone(),
        )
    };
    assert_eq!(
        twin["content"], row_message,
        "the twin's content is the row's model-visible text: {twin:?}"
    );
    let (count, _, _) = inbox.count();
    let (_, expected_text) =
        bh_core::session_engine::inbox::arrival_notice(&arrivals.lock().unwrap(), count);
    let expected_text = inbox.with_persistence_error_clause(expected_text);
    assert_eq!(
        twin,
        bh_core::session_engine::inbox::create_inbox_notice_row(
            &expected_text,
            bh_types::inbox_notice::INBOX_NOTICE_CLASS_ARRIVAL,
            admitted_at,
        ),
        "the twin re-rendered its content and kept its admission identity"
    );
    assert!(
        rows.iter()
            .any(|(text, _, _)| text.starts_with("[inbox reminder] 1 message still waiting")),
        "the reminder re-rendered with the live count: {rows:?}"
    );
    // A restart restores the row without its batch: the refresh rebuilds
    // coverage over the waiting set instead of dropping a wake unread
    // messages still need.
    {
        arrivals.lock().unwrap().clear();
        refresh_inbox_wake_rows(&worker.core, &arrivals, &inbox);
        let rows = steering_rows(&worker);
        assert!(
            rows.iter()
                .any(|(text, _, _)| text.contains("1 new message (factory-progress)")),
            "the recovered row survives with the waiting message: {rows:?}"
        );
    }
    // The final drain empties the store: both rows retract.
    let rest = inbox.drain();
    assert_eq!(rest.len(), 1);
    refresh_inbox_wake_rows(&worker.core, &arrivals, &inbox);
    let rows = steering_rows(&worker);
    assert!(
        rows.is_empty(),
        "an emptied store leaves no stale wake row: {rows:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// The read hook retracts the wake rows and refreshes the queue-strip
/// projection for subscribed clients (the kernel's read handler runs the
/// engine's installed seam after every drain).
#[tokio::test]
async fn the_read_hook_refreshes_the_wake_rows_and_their_action_events() {
    let (worker, inbox, _dir) = faux_worker_with_inbox();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    let mut subscription = worker.events.subscribe();
    // The delivery routes into the store, queues the notice, and emits
    // the strip refresh (the direct route's parity).
    let delivered = worker
        .dispatch(
            "worker_deliver_message",
            &json!({
                "targetActiveSessionId": "target-session",
                "message": "waiting",
                "sender": { "activeSessionId": "peer-1" },
            }),
        )
        .await;
    assert!(delivered.success, "delivery failed: {delivered:?}");
    assert_eq!(inbox.count().0, 1);
    admit_reminder_while_idle(&worker, &worker.work_notify, &inbox);
    let delivery_frames = {
        let mut frames = Vec::new();
        while let Ok(frame) = subscription.try_recv() {
            if frame.outbound_type == "session_event" {
                if let Ok(outbound) = serde_json::from_slice::<serde_json::Value>(&frame.payload) {
                    frames.push(outbound["event"].clone());
                }
            }
        }
        frames
    };
    assert!(
        delivery_frames.iter().any(|event| {
            event.get("type").and_then(Value::as_str) == Some("session_action_update")
        }),
        "the delivery refreshed the strip: {delivery_frames:?}"
    );
    // The agent reads: the store drains, then the installed seam runs.
    let drained = inbox.drain();
    assert_eq!(drained.len(), 1);
    let hook = worker
        .agent_engine
        .as_ref()
        .expect("the faux engine")
        .inbox_read_hook()
        .expect("the worker installed the seam");
    hook(&inbox);
    let rows = steering_rows(&worker);
    assert!(
        rows.is_empty(),
        "the drain hook retracts the stale rows: {rows:?}"
    );
    let hook_frames = {
        let mut frames = Vec::new();
        while let Ok(frame) = subscription.try_recv() {
            if frame.outbound_type == "session_event" {
                if let Ok(outbound) = serde_json::from_slice::<serde_json::Value>(&frame.payload) {
                    frames.push(outbound["event"].clone());
                }
            }
        }
        frames
    };
    assert!(
        hook_frames.iter().any(|event| {
            event.get("type").and_then(Value::as_str) == Some("session_action_update")
        }),
        "the retraction refreshed the strip: {hook_frames:?}"
    );
    // A late strip refresh over the drained state recomputes under the
    // emission lock and stays silent: the drained notice is never
    // republished from a stale copy.
    crate::worker::emit_action_update_fresh(&worker.core, &worker.events).unwrap();
    assert!(
        subscription.try_recv().is_err(),
        "a refresh over the already-published strip stays silent"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A live batch drained to nothing drops its arrival row (older unread
/// mail keeps its reminder); only an unknown recovered batch rebuilds.
#[tokio::test]
async fn a_drained_live_batch_drops_its_row_without_rebuilding() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().busy = true;
    // An older message waits without ever being covered by the row.
    inbox.push(
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "older",
        ),
        500,
    );
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "covered",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    // The read takes the covered arrival only; the live batch trims to
    // nothing while the older message stays.
    let taken = inbox.drain_matching(&bh_core::session_engine::inbox::InboxReadFilter {
        since_ms: Some(1_000),
        ..Default::default()
    });
    assert_eq!(taken.len(), 1);
    assert_eq!(inbox.count().0, 1, "the older message waits");
    refresh_inbox_wake_rows(&worker.core, &arrivals, &inbox);
    let rows = steering_rows(&worker);
    assert!(
        rows.is_empty(),
        "the drained live batch drops its row instead of re-announcing: {rows:?}"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A restored queue snapshot's arrival row comes back with an EMPTY
/// process-local batch (the batch is runtime routing state, never
/// persisted). Collecting its bash notice must reconcile against the
/// durable waiters: the shared refresh refills the batch from the live
/// messages, so the surviving unread message keeps its re-rendered wake
/// instead of the row vanishing as if the inbox were empty.
#[tokio::test]
async fn a_recovered_empty_arrivals_batch_keeps_the_remaining_wake_after_bash_collection() {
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
            "recovery survivor full body",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let initial_waiting = inbox.waiting_messages();
    assert_eq!(initial_waiting.len(), 2);
    let (persisted_steering, persisted_follow_up, _) = super::queue::restore_queue_snapshot(
        worker
            .recovery
            .lock()
            .unwrap()
            .as_ref()
            .expect("the recovery journal is open"),
        "target-session",
    );
    assert!(persisted_follow_up.is_empty());
    assert_eq!(persisted_steering.len(), 1);
    assert_eq!(
        persisted_steering[0].queue_key.as_deref(),
        Some(INBOX_ARRIVAL_QUEUE_KEY)
    );
    assert_eq!(
        persisted_steering[0].message,
        bh_core::session_engine::inbox::arrival_notice(&initial_waiting, 2).1
    );

    // Restore the durable queue and a freshly opened inbox, while the
    // process-local arrival batch starts empty as it does on worker
    // construction.
    let (steering, follow_up, suspended) = super::queue::restore_queue_snapshot(
        worker
            .recovery
            .lock()
            .unwrap()
            .as_ref()
            .expect("the recovery journal is open"),
        "target-session",
    );
    {
        let mut core = worker.core.lock().unwrap();
        core.steering = steering;
        core.follow_up = follow_up;
        core.queued_input_suspended = suspended;
    }
    let session_dir = worker
        .config
        .recovery_journal_path
        .parent()
        .expect("the session directory")
        .to_path_buf();
    drop(inbox);
    drop(arrivals);
    let inbox = Arc::new(SessionInbox::open(Some(&session_dir)));
    let arrivals = bh_core::session_engine::inbox::InboxArrivals::default();
    assert!(arrivals.lock().unwrap().is_empty());
    assert_eq!(inbox.waiting_messages(), initial_waiting);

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

    let remaining = inbox.waiting_messages();
    assert_eq!(remaining, vec![initial_waiting[1].clone()]);
    assert_eq!(
        remaining[0].meta,
        json!({ "text": "recovery survivor full body" })
    );
    assert_eq!(arrivals.lock().unwrap().as_slice(), remaining.as_slice());
    let (expected_preview, expected_text) =
        bh_core::session_engine::inbox::arrival_notice(&remaining, 1);
    assert_eq!(
        steering_rows(&worker),
        vec![(expected_text, Some(expected_preview), true)],
        "the persisted wake is re-rendered for the surviving unread message"
    );
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// Three ignored wake turns pause background wakes: the reminder admits
/// nothing, an arrival stays queued without waking, and only a high-priority
/// arrival wakes the paused session.
/// A wake turn that used tools did work (a subagent checking its own shells after a bash-done
/// wake without reading the inbox), so it never counts toward the pause.
#[tokio::test]
async fn a_wake_turn_that_used_tools_is_not_ignored() {
    let (worker, _inbox, _arrivals, _notify) = routing_state();
    let mut core = worker.core.lock().unwrap();
    for _ in 0..5 {
        core.tool_uses_at_pickup = core.tool_use_count;
        core.tool_use_count += 1;
        assert!(!core.settle_background_wake(1));
    }
    assert!(!core.background_wakes_paused());
}

#[tokio::test]
async fn three_ignored_wakes_pause_background_wakes() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    {
        let mut core = worker.core.lock().unwrap();
        assert!(!core.settle_background_wake(1));
        assert!(!core.settle_background_wake(1));
        assert!(
            core.settle_background_wake(1),
            "the third ignored wake pauses"
        );
        assert!(core.background_wakes_paused());
    }
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "[bash-done pid:1 exit:0]",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    admit_reminder_while_idle(&worker, &notify, &inbox);
    {
        let core = worker.core.lock().unwrap();
        assert_eq!(
            core.steering.len(),
            1,
            "the arrival row stays queued and the reminder admits nothing"
        );
        assert!(core.holds_background_wakes());
    }
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        priority_notice("high", "urgent"),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    let core = worker.core.lock().unwrap();
    assert!(
        !core.holds_background_wakes(),
        "a high-priority arrival wakes a paused session"
    );
    drop(core);
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}

/// A drained inbox read ends the ignored-wake streak, so the next arrival
/// still wakes; the wake turn that read is not counted as ignored.
#[tokio::test]
async fn a_drained_read_resets_the_ignored_wake_streak() {
    let (worker, inbox, arrivals, notify) = routing_state();
    worker.dispatch("clear_queue", &json!({})).await;
    worker.core.lock().unwrap().ignored_background_wakes = 2;
    let _ = admit_inbox_notice(
        &worker.recovery,
        &worker.core,
        &notify,
        &inbox,
        &arrivals,
        inbox_notice(
            bh_core::session_engine::inbox::INBOX_CLASS_BASH_DONE,
            "[bash-done pid:2 exit:0]",
        ),
        Lane::Steering,
        || false,
        |_, _| None,
        None,
    );
    inbox.drain();
    withdraw_drained_inbox_notice(
        &worker.recovery,
        &worker.core,
        &arrivals,
        &inbox,
        worker.engine.as_ref(),
    );
    let mut core = worker.core.lock().unwrap();
    assert!(
        !core.settle_background_wake(1),
        "the wake turn that read its inbox is not ignored"
    );
    assert_eq!(core.ignored_background_wakes, 0);
    assert!(!core.holds_background_wakes());
    drop(core);
    let _ = std::fs::remove_dir_all(worker.config.socket_path.parent().unwrap());
}
