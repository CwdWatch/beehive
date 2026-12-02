use super::*;
use crate::kernel::shared::HostRequestPayload;
use bh_types::inbox_notice::{INBOX_NOTICE_CLASS_ARRIVAL, INBOX_NOTICE_CLASS_REMINDER};
use std::io::Write as _;

fn message(id: &str, class: &str, arrived_at_ms: u64, text: &str) -> InboxMessage {
    InboxMessage {
        id: id.to_string(),
        class: class.to_string(),
        arrived_at_ms,
        sender: None,
        text: text.to_string(),
        meta: Value::Null,
    }
}

fn notice(sender: &str, class: &'static str, text: &str, meta: Value) -> InboxNotice {
    InboxNotice {
        class,
        sender: Some(sender.to_string()),
        text: text.to_string(),
        meta,
    }
}

#[test]
fn reminders_follow_message_priority_without_consuming_waiters() {
    let inbox = SessionInbox::in_memory();
    let long = format!("{}tail", "λ".repeat(200));
    for i in 0..6 {
        inbox.push(
            notice(
                "child",
                INBOX_CLASS_AGENT_MESSAGE,
                if i == 0 { &long } else { "short" },
                json!({ "priority": "medium" }),
            ),
            i,
        );
    }
    let (priority, preview) = inbox.unread_reminder().expect("medium wakes");
    assert_eq!(priority, InboxPriority::Medium);
    assert!(preview.contains("child: λ") && preview.contains("1 more medium-priority unread"));
    assert!(!preview.contains("tail"));
    assert_eq!(inbox.count().0, 6, "a reminder never consumes messages");

    let low = SessionInbox::in_memory();
    low.push(
        notice(
            "child",
            INBOX_CLASS_AGENT_MESSAGE,
            "background",
            json!({ "priority": "low" }),
        ),
        1,
    );
    assert!(
        low.unread_reminder().is_none(),
        "a low-only inbox is silent"
    );

    let machine = SessionInbox::in_memory();
    machine.push(
        notice(
            "job",
            INBOX_CLASS_BASH_DONE,
            "done",
            json!({ "priority": "low" }),
        ),
        1,
    );
    assert_eq!(
        machine.unread_reminder().map(|(priority, _)| priority),
        Some(InboxPriority::Default),
        "machine metadata never suppresses its historical notice"
    );
}

/// Push, drain, and count round-trip through the store's in-memory
/// surface; ids stay monotonic across a drain.
#[test]
fn push_drain_and_count_round_trip() {
    let inbox = SessionInbox::in_memory();
    assert_eq!(inbox.count(), (0, None, BTreeMap::new()));
    let first = inbox.push(
        notice("sleep 1", INBOX_CLASS_BASH_DONE, "done", json!({"pid": 1})),
        1_000,
    );
    let second = inbox.push(
        notice(
            "r1",
            INBOX_CLASS_FACTORY_PROGRESS,
            "milestone",
            json!({"runId": "r1"}),
        ),
        2_000,
    );
    assert_eq!(first.id, "inbox-1");
    assert_eq!(second.id, "inbox-2");
    let (count, oldest, classes) = inbox.count();
    assert_eq!(count, 2);
    assert_eq!(oldest, Some(1_000));
    assert_eq!(
        classes,
        BTreeMap::from([
            (INBOX_CLASS_BASH_DONE.to_string(), 1),
            (INBOX_CLASS_FACTORY_PROGRESS.to_string(), 1),
        ])
    );
    let drained = inbox.drain();
    assert_eq!(drained.len(), 2);
    assert_eq!(drained[0].text, "done");
    assert_eq!(drained[0].meta, json!({"pid": 1}));
    assert_eq!(drained[0].arrived_at_ms, 1_000);
    assert_eq!(inbox.count(), (0, None, BTreeMap::new()));
    // Ids keep counting after a drain.
    let third = inbox.push(
        notice("echo 4", INBOX_CLASS_BASH_DONE, "next", json!({})),
        3_000,
    );
    assert_eq!(third.id, "inbox-3");
}

/// A collected bash completion withdraws its own message: the
/// pid+command pair matches (pids are reused), a different command
/// under the same pid stays, and an unknown pair withdraws nothing.
#[test]
fn withdraw_bash_completion_drains_only_the_matching_message() {
    let inbox = SessionInbox::in_memory();
    inbox.push(
        notice(
            "sleep 1",
            INBOX_CLASS_BASH_DONE,
            "first",
            json!({"pid": 11, "command": "sleep 1", "exitCode": 0}),
        ),
        1_000,
    );
    let second = inbox.push(
        notice(
            "sleep 2",
            INBOX_CLASS_BASH_DONE,
            "second",
            json!({"pid": 11, "command": "sleep 2", "exitCode": 0}),
        ),
        2_000,
    );
    let kept = inbox.push(
        notice(
            "r1",
            INBOX_CLASS_FACTORY_PROGRESS,
            "milestone",
            json!({"pid": 11, "runId": "r1"}),
        ),
        3_000,
    );
    assert_eq!(second.id, "inbox-2");
    assert!(
        inbox.withdraw_bash_completion(11, "make targets").is_none(),
        "an unmatched pair withdraws nothing"
    );
    let withdrawn = inbox
        .withdraw_bash_completion(11, "sleep 1")
        .expect("the matching pair withdraws");
    assert_eq!(withdrawn.text, "first");
    assert_eq!(
        withdrawn.meta,
        json!({"pid": 11, "command": "sleep 1", "exitCode": 0})
    );
    let drained = inbox.drain();
    assert_eq!(
        drained,
        vec![second, kept],
        "only the matching pair withdrew"
    );
}

/// A withdrawn message does not survive a restart: the journal's
/// withdrawal record removes it from the replayed pending set, and
/// the id counter keeps counting past it.
#[test]
fn a_withdrawn_message_does_not_survive_a_restart() {
    let dir = tempfile::tempdir().unwrap();
    {
        let inbox = SessionInbox::open(Some(dir.path()));
        inbox.push(
            notice(
                "sleep 1",
                INBOX_CLASS_BASH_DONE,
                "collected",
                json!({"pid": 11, "command": "sleep 1"}),
            ),
            1_000,
        );
        inbox.push(
            notice(
                "sleep 2",
                INBOX_CLASS_BASH_DONE,
                "waiting",
                json!({"pid": 12, "command": "sleep 2"}),
            ),
            2_000,
        );
        let withdrawn = inbox
            .withdraw_bash_completion(11, "sleep 1")
            .expect("the collected message withdraws");
        assert_eq!(withdrawn.id, "inbox-1");
    }
    let inbox = SessionInbox::open(Some(dir.path()));
    let drained = inbox.drain();
    let replayed = InboxMessage {
        id: "inbox-2".to_string(),
        class: INBOX_CLASS_BASH_DONE.to_string(),
        arrived_at_ms: 2_000,
        sender: Some("sleep 2".to_string()),
        text: "waiting".to_string(),
        meta: json!({"pid": 12, "command": "sleep 2"}),
    };
    assert_eq!(
        drained,
        vec![replayed],
        "the restart replayed only the unwithdrawn message"
    );
    let next = inbox.push(
        notice("echo", INBOX_CLASS_BASH_DONE, "next", json!({})),
        3_000,
    );
    assert_eq!(next.id, "inbox-3", "the id counter replayed");
}

/// The withdrawal's crash window is the order of its two steps: the
/// Withdrawn record must be durable before the store drops the
/// message (the push/drain order), because a torn write between
/// them resurrects the collected bash-done on restart. The window
/// has no runtime seam — both steps run under the state lock, and
/// a failed append leaves the same journal either way — so the pin
/// holds the function's own source order and goes red when the
/// remove moves ahead of the journal append.
#[test]
fn the_withdrawal_journals_before_the_store_remove() {
    let source = include_str!("../inbox.rs");
    let function = source
        .split_once("pub fn withdraw_bash_completion")
        .expect("the source names the withdrawal");
    let body = function
        .1
        .split_once("\n    }\n")
        .expect("the withdrawal closes its section")
        .0;
    let journal = body
        .find("append_journal")
        .expect("the withdrawal journals");
    let remove = body
        .find("state.messages.remove(position)")
        .expect("the withdrawal removes from the store");
    assert!(
        journal < remove,
        "the Withdrawn record must reach the journal before the store removes the message"
    );
}

/// A journal write failure degrades to memory-only and says so: the
/// error slot holds the failure across later successful appends too
/// (the append-only journal never re-persists the failed records)
/// until a full rewrite re-persists the pending set.
#[test]
fn a_journal_write_failure_surfaces_until_a_rewrite() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    let inbox = SessionInbox::open(Some(dir.path()));
    inbox.push(
        notice("sleep 1", INBOX_CLASS_BASH_DONE, "first", json!({"pid": 1})),
        1_000,
    );
    assert_eq!(inbox.persistence_error(), None, "the first write succeeded");
    // A directory in the journal's place fails the append even when
    // the tests run as root (chmod alone does not).
    std::fs::remove_file(&journal).unwrap();
    std::fs::create_dir(&journal).unwrap();
    inbox.push(
        notice(
            "sleep 2",
            INBOX_CLASS_BASH_DONE,
            "second",
            json!({"pid": 2}),
        ),
        2_000,
    );
    let error = inbox
        .persistence_error()
        .expect("the failed append surfaced");
    assert!(
        error.contains("inbox.jsonl"),
        "the error names the journal: {error}"
    );
    // The in-process surface stays truthful: both messages wait.
    assert_eq!(inbox.count().0, 2);
    std::fs::remove_dir(&journal).unwrap();
    inbox.push(
        notice("sleep 3", INBOX_CLASS_BASH_DONE, "third", json!({"pid": 3})),
        3_000,
    );
    assert!(
        inbox.persistence_error().is_some(),
        "a later append never re-persists the failed record: the clause stays"
    );
    // The next full rewrite re-persists every pending message: the
    // only append-only-safe clear.
    inbox.compact_journal();
    assert_eq!(
        inbox.persistence_error(),
        None,
        "the rewrite re-persisted the pending set"
    );
}

/// The journal appends one line per push and drain, and an open
/// replays the messages in order with the id counter caught up.
#[test]
fn journal_appends_and_replays() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    {
        let inbox = SessionInbox::open(Some(dir.path()));
        inbox.push(
            notice(
                "sleep 1",
                INBOX_CLASS_BASH_DONE,
                "first",
                json!({"pid": 11}),
            ),
            1_000,
        );
        inbox.push(
            notice(
                "r",
                INBOX_CLASS_FACTORY_PROGRESS,
                "second",
                json!({"runId": "r"}),
            ),
            2_000,
        );
    }
    // The in-process compaction rewrote the journal to the id
    // counter record plus the pending messages: one line each.
    let content = std::fs::read_to_string(&journal).unwrap();
    assert_eq!(content.lines().count(), 3, "journal: {content}");
    assert!(
        content.starts_with("{\"kind\":\"counter\""),
        "the counter record leads: {content}"
    );
    // The simulated restart: a fresh open replays both messages.
    let inbox = SessionInbox::open(Some(dir.path()));
    let (count, oldest, classes) = inbox.count();
    assert_eq!(count, 2);
    assert_eq!(oldest, Some(1_000));
    assert_eq!(classes[INBOX_CLASS_BASH_DONE], 1);
    assert_eq!(classes[INBOX_CLASS_FACTORY_PROGRESS], 1);
    let drained = inbox.drain();
    assert_eq!(drained[0].id, "inbox-1");
    assert_eq!(drained[0].text, "first");
    assert_eq!(drained[1].text, "second");
    // The drain marker survives a restart as an empty inbox.
    let reopened = SessionInbox::open(Some(dir.path()));
    assert_eq!(reopened.count(), (0, None, BTreeMap::new()));
    let next = reopened.push(
        notice("echo 3", INBOX_CLASS_BASH_DONE, "third", json!({})),
        3_000,
    );
    assert_eq!(next.id, "inbox-3", "the id counter replayed");
}

/// A torn journal tail degrades to the readable records.
#[test]
fn a_torn_journal_tail_degrades_to_the_readable_records() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    let mut file = std::fs::File::create(&journal).unwrap();
    let record = serde_json::to_value(InboxRecord::Message(message(
        "inbox-1",
        INBOX_CLASS_BASH_DONE,
        1_000,
        "done",
    )))
    .unwrap();
    writeln!(file, "{}", serde_json::to_string(&record).unwrap()).unwrap();
    writeln!(file, "{{\"kind\":\"message\"").unwrap();
    let inbox = SessionInbox::open(Some(dir.path()));
    let (count, _, _) = inbox.count();
    assert_eq!(count, 1, "the torn tail is skipped, the record replays");
}

/// A torn append ending in invalid UTF-8 (a crash mid-write of a
/// multi-byte character) still replays the complete records: the
/// journal is replayed per record, never decoded as one string, and
/// the compaction rewrites it without the fragment.
#[test]
fn a_torn_tail_with_invalid_utf8_replays_the_complete_records() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    let mut file = std::fs::File::create(&journal).unwrap();
    let record = serde_json::to_value(InboxRecord::Message(message(
        "inbox-1",
        INBOX_CLASS_BASH_DONE,
        1_000,
        "done",
    )))
    .unwrap();
    writeln!(file, "{}", serde_json::to_string(&record).unwrap()).unwrap();
    // The torn tail: a partial record whose last write stopped mid
    // multi-byte character (invalid UTF-8, no newline).
    file.write_all(b"{\"kind\":\"message\",\"id\":\"inbox-2\",\"text\":\"ca")
        .unwrap();
    file.write_all(&[0xc3]).unwrap();
    drop(file);
    let inbox = SessionInbox::open(Some(dir.path()));
    let (count, _, _) = inbox.count();
    assert_eq!(count, 1, "the complete record replays");
    // The compaction dropped the fragment: the journal is valid
    // UTF-8 again, holding the counter record and the message.
    let content = std::fs::read_to_string(&journal).unwrap();
    assert_eq!(content.lines().count(), 2, "journal: {content}");
    assert!(
        content.starts_with("{\"kind\":\"counter\"") && content.contains("\"inbox-1\""),
        "the rewrite kept the record and dropped the fragment: {content}"
    );
}

/// A journal that cannot be read at all (here: the path is a
/// directory) starts empty but is never compacted over: the open
/// leaves the unread journal and its records untouched.
#[test]
fn an_unreadable_journal_is_never_compacted_over() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    std::fs::create_dir(&journal).unwrap();
    let inbox = SessionInbox::open(Some(dir.path()));
    assert_eq!(inbox.count(), (0, None, BTreeMap::new()));
    assert!(
        inbox.persistence_error().is_some(),
        "the unreadable journal names its degradation from the start"
    );
    assert!(journal.is_dir(), "the unread journal is left untouched");
    assert!(
        !std::fs::read_dir(dir.path())
            .unwrap()
            .flatten()
            .any(|entry| {
                entry
                    .file_name()
                    .to_string_lossy()
                    .starts_with("inbox.jsonl.tmp")
            }),
        "the skipped compaction wrote no throwaway tmp"
    );
}

/// An unreadable journal detaches the instance from the path:
/// nothing it does can erase the records a later open replays, even
/// after the read failure clears (without the detach, the drain's
/// `Drained` marker would erase the unseen record).
#[test]
fn an_unreadable_journal_detaches_the_instance_from_the_path() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    // The unreadable cause: a symlink loop (root-safe).
    std::os::unix::fs::symlink(&journal, &journal).unwrap();
    let inbox = SessionInbox::open(Some(dir.path()));
    assert_eq!(inbox.count().0, 0, "the unreadable journal starts empty");
    assert!(
        inbox.persistence_error().is_some(),
        "the detached instance keeps the unreadable degradation"
    );
    // The cause clears: the path becomes a real journal with one
    // unread record the instance never saw.
    std::fs::remove_file(&journal).unwrap();
    let record = serde_json::to_value(InboxRecord::Message(message(
        "inbox-1",
        INBOX_CLASS_BASH_DONE,
        1_000,
        "kept",
    )))
    .unwrap();
    std::fs::write(
        &journal,
        format!("{}\n", serde_json::to_string(&record).unwrap()),
    )
    .unwrap();
    // The detached instance's push and drain stay in memory; the
    // path stays untouched.
    inbox.push(
        notice("echo 1", INBOX_CLASS_BASH_DONE, "memory only", json!({})),
        2_000,
    );
    assert_eq!(inbox.drain().len(), 1);
    // A later open replays the record the detached instance never
    // saw (no drain marker sits over it).
    let reopened = SessionInbox::open(Some(dir.path()));
    let drained = reopened.drain();
    assert_eq!(drained.len(), 1, "the unseen record survives");
    assert_eq!(drained[0].text, "kept");
    assert_eq!(drained[0].id, "inbox-1");
}

/// A class withdrawal removes exactly that class, journals one
/// `Withdrawn` record per id, and replays as removed (the clear/pause
/// sweep of the durable store).
#[test]
fn withdraw_class_removes_one_class_and_replays() {
    let dir = tempfile::tempdir().unwrap();
    {
        let inbox = SessionInbox::open(Some(dir.path()));
        inbox.push(
            notice("sleep 1", INBOX_CLASS_BASH_DONE, "first", json!({})),
            1_000,
        );
        inbox.push(
            notice("peer", INBOX_CLASS_AGENT_MESSAGE, "second", json!({})),
            2_000,
        );
        inbox.push(
            notice("peer", INBOX_CLASS_AGENT_MESSAGE, "third", json!({})),
            3_000,
        );
        let removed = inbox.withdraw_class(INBOX_CLASS_AGENT_MESSAGE);
        assert_eq!(
            removed.iter().map(|m| m.text.as_str()).collect::<Vec<_>>(),
            ["second", "third"]
        );
        let (count, _, classes) = inbox.count();
        assert_eq!(count, 1);
        assert_eq!(classes[INBOX_CLASS_BASH_DONE], 1);
    }
    // The withdrawal replays: the removed ids stay gone, the other
    // class survives, and a fresh id never collides.
    let reopened = SessionInbox::open(Some(dir.path()));
    let drained = reopened.drain();
    assert_eq!(drained.len(), 1);
    assert_eq!(drained[0].text, "first");
    let next = reopened.push(
        notice("echo", INBOX_CLASS_BASH_DONE, "later", json!({})),
        4_000,
    );
    assert_eq!(next.id, "inbox-4", "the id counter keeps counting");
}

/// The compaction opts into the atomic write's fsync: the rewrite
/// must be durable before it can replace the journal.
#[test]
fn the_compaction_opts_into_the_fsync() {
    let before = crate::settings::storage::opt_in_fsync_calls();
    let dir = tempfile::tempdir().unwrap();
    let inbox = SessionInbox::open(Some(dir.path()));
    inbox.push(
        notice("sleep 1", INBOX_CLASS_BASH_DONE, "once", json!({})),
        1_000,
    );
    let _ = SessionInbox::open(Some(dir.path()));
    assert!(
        crate::settings::storage::opt_in_fsync_calls() > before,
        "the compaction's rewrite synced the temp file before the rename"
    );
}

/// The rebuild seam reuses a store over the same journal, so a failed
/// build's published appends never race a fresh open's compaction;
/// another journal opens fresh.
#[test]
fn the_rebuild_seam_reuses_the_same_journal() {
    let dir = tempfile::tempdir().unwrap();
    let first = std::sync::Arc::new(SessionInbox::open(Some(dir.path())));
    first.push(
        notice("sleep 1", INBOX_CLASS_BASH_DONE, "kept", json!({})),
        1_000,
    );
    let reused = SessionInbox::open_or_reuse(Some(&first), Some(dir.path()));
    assert!(
        std::sync::Arc::ptr_eq(&first, &reused),
        "the same journal reuses the live store"
    );
    assert_eq!(reused.count().0, 1, "the published append stays visible");
    let other = tempfile::tempdir().unwrap();
    let fresh = SessionInbox::open_or_reuse(Some(&first), Some(other.path()));
    assert!(
        !std::sync::Arc::ptr_eq(&first, &fresh),
        "another journal opens fresh"
    );
    assert_eq!(fresh.count(), (0, None, BTreeMap::new()));
    let reopened = SessionInbox::open_or_reuse(None, Some(dir.path()));
    assert_eq!(reopened.count().0, 1, "a fresh open replays the journal");
}

/// The id counter survives a drained restart: the compacted journal
/// carries the counter record, so a fresh replay keeps ids monotonic
/// instead of reissuing a spent id.
#[test]
fn the_id_counter_survives_a_drained_restart() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    {
        let inbox = SessionInbox::open(Some(dir.path()));
        inbox.push(
            notice("sleep 1", INBOX_CLASS_BASH_DONE, "first", json!({"pid": 1})),
            1_000,
        );
        inbox.push(
            notice(
                "sleep 2",
                INBOX_CLASS_BASH_DONE,
                "second",
                json!({"pid": 2}),
            ),
            2_000,
        );
        inbox.drain();
    }
    {
        // The reopen replays the drain and compacts: only the
        // counter record remains (the high-water mark, not zero).
        let reopened = SessionInbox::open(Some(dir.path()));
        assert_eq!(reopened.count(), (0, None, BTreeMap::new()));
        let content = std::fs::read_to_string(&journal).unwrap();
        assert_eq!(content.lines().count(), 1, "journal: {content}");
        assert!(
            content.contains("\"counter\"") && content.contains("\"nextId\":2"),
            "the counter record persists: {content}"
        );
    }
    // The restart over the drained journal still counts past the
    // spent ids.
    let reopened = SessionInbox::open(Some(dir.path()));
    let next = reopened.push(
        notice("echo 3", INBOX_CLASS_BASH_DONE, "third", json!({})),
        3_000,
    );
    assert_eq!(next.id, "inbox-3", "the drained counter replayed");
}

/// The notice fields project one bash completion and one factory
/// milestone; other custom rows stay unrouted.
#[test]
fn inbox_notice_fields_route_by_custom_type() {
    let bash = KernelNotice::bash_completion(4321, "sleep 1", 7);
    let fields = inbox_notice_fields(&bash).expect("the completion routes");
    assert_eq!(fields.class, INBOX_CLASS_BASH_DONE);
    assert_eq!(fields.sender.as_deref(), Some("sleep 1"));
    assert!(fields.text.contains("[bash-done pid:4321 exit:7]"));
    assert_eq!(
        fields.meta,
        json!({"pid": 4321, "command": "sleep 1", "exitCode": 7, "exitClass": "failure"})
    );
    let progress = KernelNotice {
        row: super::super::messages::create_factory_progress_message(
            "run-7",
            "budget_exceeded",
            None,
            "run budget_ms 2000 exceeded",
            1_000,
        ),
        preview_label: "Factory progress",
    };
    let fields = inbox_notice_fields(&progress).expect("the milestone routes");
    assert_eq!(fields.class, INBOX_CLASS_FACTORY_PROGRESS);
    assert_eq!(fields.sender.as_deref(), Some("run-7"));
    assert!(fields.text.contains("budget-exceeded"));
}

/// The arrival notice: one count row per batch. One message names
/// its class and the total waiting; a same-class burst its count; a
/// mixed burst the window and the per-class breakdown.
#[test]
fn arrival_notice_covers_the_batch() {
    // 14:03:00 UTC: one new message, two waiting before it.
    let at = (14 * 3600 + 3 * 60) * 1000u64;
    let single = message("inbox-3", INBOX_CLASS_BASH_DONE, at, "done");
    let (preview, text) = arrival_notice(std::slice::from_ref(&single), 3);
    assert_eq!(preview, "Inbox: 1 new message (bash-done)");
    assert!(text.contains("14:03 UTC") && text.contains("3 unread"));
    let same_class = [
        message("inbox-1", INBOX_CLASS_BASH_DONE, at - 60_000, "a"),
        message("inbox-2", INBOX_CLASS_BASH_DONE, at, "b"),
    ];
    let (preview, text) = arrival_notice(&same_class, 2);
    assert_eq!(preview, "Inbox: 2 new bash-done messages");
    assert!(text.contains("14:02-14:03 UTC") && text.contains("2 unread"));
    let batch = [
        message("inbox-1", INBOX_CLASS_BASH_DONE, at - 60_000, "a"),
        message("inbox-2", INBOX_CLASS_FACTORY_PROGRESS, at - 30_000, "b"),
        message("inbox-3", INBOX_CLASS_BASH_DONE, at, "c"),
    ];
    let (preview, text) = arrival_notice(&batch, 3);
    assert_eq!(
        preview,
        "Inbox: 3 new messages (2 bash-done, 1 factory-progress)"
    );
    assert!(text.contains("2 bash-done, 1 factory-progress") && text.contains("3 unread"));
}

/// The child-status projection: the terminal notice routes as
/// `child-exited` (the child's session name as sender, the row's
/// details as metadata) and the failure row as `child-failed`;
/// other custom rows stay unrouted.
#[test]
fn child_status_notice_fields_route_the_lifecycle_rows() {
    let terminal = serde_json::to_value(bh_types::session::AgentMessage::Custom(
        super::super::rlm_notices::create_rlm_child_terminal_notice(
            &super::super::rlm_notices::RlmChildTerminalNotice::CompletedWithoutReply {
                child_id: "sub-8fb5284a".to_string(),
                session_name: "f20-worker".to_string(),
                last_assistant_text_preview: Some("done with the task".to_string()),
            },
            1_000,
        ),
    ))
    .unwrap();
    let fields = child_status_notice_fields(&terminal).expect("the terminal routes");
    assert_eq!(fields.class, INBOX_CLASS_CHILD_EXITED);
    assert_eq!(fields.sender.as_deref(), Some("f20-worker"));
    assert!(fields
        .text
        .contains("[child-exited: no-reply child:f20-worker]"));
    assert!(fields.text.contains("done with the task"));
    assert_eq!(fields.meta["kind"], "completed_without_reply");
    assert_eq!(fields.meta["childId"], "sub-8fb5284a");
    let cancelled = serde_json::to_value(bh_types::session::AgentMessage::Custom(
        super::super::rlm_notices::create_rlm_child_terminal_notice(
            &super::super::rlm_notices::RlmChildTerminalNotice::Cancelled {
                child_id: "sub-1".to_string(),
                session_name: "lane".to_string(),
                reason: Some("Deleted by parent orchestrator".to_string()),
            },
            2_000,
        ),
    ))
    .unwrap();
    let fields = child_status_notice_fields(&cancelled).expect("the cancel routes");
    assert_eq!(fields.class, INBOX_CLASS_CHILD_EXITED);
    assert_eq!(fields.sender.as_deref(), Some("lane"));
    assert_eq!(fields.meta["kind"], "cancelled");
    let failure = serde_json::to_value(bh_types::session::AgentMessage::Custom(
        super::super::rlm_notices::create_rlm_child_failure_message("sub-9", "lane", "boom", 3_000),
    ))
    .unwrap();
    let fields = child_status_notice_fields(&failure).expect("the failure routes");
    assert_eq!(fields.class, INBOX_CLASS_CHILD_FAILED);
    assert_eq!(fields.sender.as_deref(), Some("lane"));
    assert!(fields.text.contains("[child-failed child:lane]"));
    assert_eq!(fields.meta["error"], "boom");
    assert!(
        child_status_notice_fields(&json!({"customType": "agent_message"})).is_none(),
        "a non-lifecycle row stays unrouted"
    );
}

/// The heartbeat projection: the fired delivery row routes as the
/// `heartbeat` class with the job id as sender and the row's details
/// as metadata.
#[test]
fn heartbeat_notice_fields_route_the_fired_prompt() {
    let job = pa_core_cron_job();
    let row = super::super::messages::create_heartbeat_prompt_message(&job, 4_000);
    let fields = heartbeat_notice_fields(&job.id, &row).expect("the fire routes");
    assert_eq!(fields.class, INBOX_CLASS_HEARTBEAT);
    assert_eq!(fields.sender.as_deref(), Some("hb-1"));
    assert!(fields.text.contains("[heartbeat: every 10m run#3]"));
    assert!(fields.text.contains("nudge the mission"));
    assert_eq!(fields.meta["jobId"], "hb-1");
    assert_eq!(fields.meta["runCount"], 3);
}

fn pa_core_cron_job() -> crate::cron::AgentCronJob {
    crate::cron::AgentCronJob {
        id: "hb-1".to_string(),
        status: crate::cron::JobStatus::Active,
        source: Some("rlm_heartbeat".to_string()),
        runtime_kind: None,
        delivery_mode: Some(crate::cron::DeliveryMode::Steer),
        active_session_id: "a1".to_string(),
        session_id: "s1".to_string(),
        session_file: String::new(),
        cwd: "/w".to_string(),
        label: None,
        prompt: "nudge the mission".to_string(),
        schedule: crate::cron::AgentCronSchedule {
            kind: crate::cron::ScheduleKind::Interval,
            expression: "every 10m".to_string(),
            interval_ms: Some(600_000),
        },
        created_at: "2026-11-12T18:00:00.000Z".to_string(),
        updated_at: "2026-11-12T18:00:00.000Z".to_string(),
        next_run_at: Some("2026-11-12T18:20:00.000Z".to_string()),
        last_run_at: None,
        last_skipped_at: None,
        last_error: None,
        run_count: 3,
    }
}

/// The reminder names the waiting count only (a minimal nudge, no
/// content and no oldest-wait detail).
#[test]
fn reminder_notice_names_the_wait() {
    assert_eq!(
        reminder_notice(3),
        "[inbox reminder] 3 messages still waiting — rlm.inbox.read()"
    );
    assert_eq!(
        reminder_notice(1),
        "[inbox reminder] 1 message still waiting — rlm.inbox.read()"
    );
}

/// A targeted read takes exactly the messages the filter matches
/// (class, sender, and arrival window, `ANDed`) and leaves the rest
/// waiting; the journal replays exactly the taken ids, so a restart
/// keeps the untouched messages.
#[test]
fn a_targeted_read_takes_only_the_matching_messages() {
    let dir = tempfile::tempdir().unwrap();
    {
        let inbox = SessionInbox::open(Some(dir.path()));
        inbox.push(
            notice("sleep 1", INBOX_CLASS_BASH_DONE, "first", json!({})),
            1_000,
        );
        inbox.push(
            notice("peer", INBOX_CLASS_AGENT_MESSAGE, "second", json!({})),
            2_000,
        );
        inbox.push(
            notice("sleep 2", INBOX_CLASS_BASH_DONE, "third", json!({})),
            3_000,
        );
        // Class: the two bash-done messages leave, the agent message
        // stays.
        let taken = inbox.drain_matching(&InboxReadFilter {
            class: Some(INBOX_CLASS_BASH_DONE.to_string()),
            ..Default::default()
        });
        assert_eq!(
            taken.iter().map(|m| m.text.as_str()).collect::<Vec<_>>(),
            ["first", "third"]
        );
        // An empty window and an unknown sender take nothing.
        assert!(inbox
            .drain_matching(&InboxReadFilter {
                since_ms: Some(10_000),
                ..Default::default()
            })
            .is_empty());
        assert!(inbox
            .drain_matching(&InboxReadFilter {
                sender: Some("nobody".to_string()),
                ..Default::default()
            })
            .is_empty());
        assert_eq!(inbox.count().0, 1, "the unmatched message stays");
    }
    // The partial read replays: exactly the taken ids are gone, the
    // untouched agent message survives the restart.
    let reopened = SessionInbox::open(Some(dir.path()));
    let (count, _, classes) = reopened.count();
    assert_eq!(count, 1);
    assert_eq!(classes[INBOX_CLASS_AGENT_MESSAGE], 1);
    // Sender plus arrival window (ANDed) then takes it.
    let taken = reopened.drain_matching(&InboxReadFilter {
        sender: Some("peer".to_string()),
        since_ms: Some(2_000),
        before_ms: Some(2_001),
        ..Default::default()
    });
    assert_eq!(taken.len(), 1);
    assert_eq!(taken[0].text, "second");
    assert_eq!(reopened.count().0, 0);
}

/// A fragment left by an interrupted append never swallows the next
/// record: the next append writes the missing line boundary first,
/// so the fragment stays its own (skipped) line.
#[test]
fn a_fragment_never_swallows_the_next_record() {
    let dir = tempfile::tempdir().unwrap();
    let journal = dir.path().join(INBOX_JOURNAL_FILE);
    {
        let mut file = std::fs::File::create(&journal).unwrap();
        file.write_all(b"{\"kind\":\"message\",\"id\":\"inbox-1\",\"te")
            .unwrap();
    }
    // The store attaches straight over the fragment (the shape an
    // interrupted append leaves mid-session; a fresh open would have
    // compacted it away instead).
    let store = SessionInbox {
        journal: Some(journal),
        state: Mutex::new(InboxState::default()),
        persistence_error: Mutex::new(None),
        read_hook: Mutex::new(None),
    };
    store.push(
        notice(
            "echo 1",
            INBOX_CLASS_BASH_DONE,
            "after the fragment",
            json!({}),
        ),
        1_000,
    );
    drop(store);
    let reopened = SessionInbox::open(Some(dir.path()));
    let (count, _, _) = reopened.count();
    assert_eq!(count, 1, "the record after the fragment replays");
    let drained = reopened.drain();
    assert_eq!(drained[0].text, "after the fragment");
}

/// The notice row: `content` is the notice text byte-identical (the
/// persistence clause included), the details carry the inbox-system
/// sender and the notice class, and the row parses as the engine's
/// injected-turn shape (`AgentMessage::Custom`), so a delivered turn's
/// model context is exactly the notice text.
#[test]
fn inbox_notice_row_carries_the_text_and_the_sender_identity() {
    let arrival = format!(
        "[inbox 14:03 UTC] 1 new message (bash-done); total waiting: 3. Read them with rlm.inbox.read(). {INBOX_PERSISTENCE_ERROR_CLAUSE}"
    );
    let reminder = format!("{} {INBOX_PERSISTENCE_ERROR_CLAUSE}", reminder_notice(3));
    for (class, text) in [
        (INBOX_NOTICE_CLASS_ARRIVAL, arrival),
        (INBOX_NOTICE_CLASS_REMINDER, reminder),
    ] {
        let row = create_inbox_notice_row(&text, class, 1_730_000_000_000);
        // Whole-object equality: the exact wire shape, no extra keys,
        // every field present at once.
        let expected = json!({
            "role": "custom",
            "customType": INBOX_NOTICE_CUSTOM_TYPE,
            "content": text,
            "display": true,
            "details": { "sender": INBOX_NOTICE_SENDER, "class": class },
            "timestamp": 1_730_000_000_000u64,
        });
        assert_eq!(row, expected, "the {class} notice row");
        match serde_json::from_value::<bh_types::session::AgentMessage>(expected) {
            Ok(bh_types::session::AgentMessage::Custom(custom)) => {
                assert_eq!(custom.content.text(), text);
            }
            other => panic!("the notice row must parse as AgentMessage::Custom: {other:?}"),
        }
    }
}

/// The host handlers drain on read and summarize on count.
/// The envelope shape the kernel manager really delivers: the
/// host-request routing `type` key rides beside the filter fields (the
/// runtime puts the request type last), so the read handler must treat
/// it as transport metadata, never an unknown filter field — a bare
/// enveloped read drains all, a filtered one drains only its class.
#[tokio::test]
async fn the_read_handler_treats_the_envelope_routing_key_as_transport() {
    let inbox = Arc::new(SessionInbox::in_memory());
    let mut handlers = HostRequestHandlers::default();
    register_inbox_host_handlers(&inbox, &mut handlers);
    inbox.push(
        notice(
            "peer",
            INBOX_CLASS_AGENT_MESSAGE,
            "the agent mail",
            json!({}),
        ),
        1_000,
    );
    inbox.push(
        notice(
            "child",
            INBOX_CLASS_FACTORY_PROGRESS,
            "the child notice",
            json!({}),
        ),
        2_000,
    );
    let read = handlers
        .get(INBOX_READ_REQUEST_TYPE)
        .expect("read registered")
        .clone();
    let enveloped = |class: Option<&str>| {
        let read = read.clone();
        let class = class.map(str::to_string);
        async move {
            let mut data = json!({ "type": INBOX_READ_REQUEST_TYPE });
            if let Some(class) = class {
                data["class"] = json!(class);
            }
            read(HostRequestPayload { data }).await
        }
    };
    let filtered = enveloped(Some(INBOX_CLASS_FACTORY_PROGRESS))
        .await
        .expect("the routing key is not an unknown filter field");
    assert_eq!(filtered["drainedCount"], 1);
    assert_eq!(
        inbox
            .waiting_messages()
            .into_iter()
            .map(|message| message.text)
            .collect::<Vec<_>>(),
        ["the agent mail"]
    );
    let bare = enveloped(None).await.expect("a bare read drains the rest");
    assert_eq!(bare["drainedCount"], 1);
    assert!(inbox.waiting_messages().is_empty());
}

/// A filter with an unknown field is a REQUEST ERROR that drains
/// nothing: silently reading it as an empty filter would drain the
/// whole inbox on a typo. Known fields, a mixed known+unknown filter,
/// an empty object, and a null payload keep their documented behavior.
#[tokio::test]
async fn unknown_read_filter_fields_do_not_drain_the_inbox() {
    let inbox = Arc::new(SessionInbox::in_memory());
    let mut handlers = HostRequestHandlers::default();
    register_inbox_host_handlers(&inbox, &mut handlers);
    let pushed = Arc::new(std::sync::atomic::AtomicUsize::new(0));
    {
        let pushed = Arc::clone(&pushed);
        inbox.set_read_hook(Arc::new(move |_inbox| {
            pushed.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        }));
    }
    inbox.push(
        notice(
            "peer",
            INBOX_CLASS_AGENT_MESSAGE,
            "keep this message",
            json!({}),
        ),
        1_000,
    );
    inbox.push(
        notice(
            "child",
            INBOX_CLASS_FACTORY_PROGRESS,
            "keep this child notice",
            json!({}),
        ),
        2_000,
    );
    let read = handlers
        .get(INBOX_READ_REQUEST_TYPE)
        .expect("read registered")
        .clone();
    let read_with = |data| {
        let read = read.clone();
        async move { read(HostRequestPayload { data }).await }
    };
    let waiting_texts = || {
        inbox
            .waiting_messages()
            .into_iter()
            .map(|message| message.text)
            .collect::<Vec<_>>()
    };

    let unknown_only = read_with(json!({ "inbox_clas": INBOX_CLASS_AGENT_MESSAGE })).await;
    assert!(
        unknown_only.is_err(),
        "an unknown-only filter must be rejected"
    );
    assert_eq!(
        waiting_texts(),
        ["keep this message", "keep this child notice"],
        "the malformed request must leave every message unread"
    );
    assert_eq!(
        pushed.load(std::sync::atomic::Ordering::SeqCst),
        0,
        "validation precedes the read hook"
    );

    let mixed_unknown = read_with(json!({
        "class": INBOX_CLASS_AGENT_MESSAGE,
        "inbox_clas": INBOX_CLASS_AGENT_MESSAGE,
    }))
    .await;
    assert!(
        mixed_unknown.is_err(),
        "known fields do not excuse an unknown field"
    );
    assert_eq!(
        waiting_texts(),
        ["keep this message", "keep this child notice"],
        "the mixed malformed request must leave every message unread"
    );
    assert_eq!(
        pushed.load(std::sync::atomic::Ordering::SeqCst),
        0,
        "validation precedes the read hook"
    );

    let known = read_with(json!({ "class": INBOX_CLASS_AGENT_MESSAGE }))
        .await
        .expect("a known-only filter reads");
    assert_eq!(known["drainedCount"], 1);
    assert_eq!(waiting_texts(), ["keep this child notice"]);
    let empty_object = read_with(json!({})).await.expect("an empty filter reads");
    assert_eq!(empty_object["drainedCount"], 1);
    assert_eq!(
        pushed.load(std::sync::atomic::Ordering::SeqCst),
        2,
        "a validated read drains"
    );
}

#[tokio::test]
async fn read_drains_and_count_summarizes() {
    let inbox = Arc::new(SessionInbox::in_memory());
    let mut handlers = HostRequestHandlers::default();
    register_inbox_host_handlers(&inbox, &mut handlers);
    inbox.push(
        notice(
            "the command",
            INBOX_CLASS_BASH_DONE,
            "the command finished",
            json!({"pid": 1}),
        ),
        1_000,
    );
    inbox.push(
        notice(
            "r1",
            INBOX_CLASS_FACTORY_PROGRESS,
            "the run paused",
            json!({"runId": "r1"}),
        ),
        2_000,
    );
    let count = handlers
        .get(INBOX_COUNT_REQUEST_TYPE)
        .expect("count registered")
        .clone();
    let reply = count(HostRequestPayload { data: json!({}) }).await.unwrap();
    assert_eq!(
        reply,
        json!({
            "count": 2,
            "oldestArrivedAtMs": 1_000,
            "classes": { "bash-done": 1, "factory-progress": 1 },
        })
    );
    let read = handlers
        .get(INBOX_READ_REQUEST_TYPE)
        .expect("read registered")
        .clone();
    let reply = read(HostRequestPayload { data: json!({}) }).await.unwrap();
    assert_eq!(reply["drainedCount"], 2);
    let messages = reply["messages"].as_array().unwrap();
    assert_eq!(messages[0]["id"], "inbox-1");
    assert_eq!(messages[0]["class"], "bash-done");
    assert_eq!(messages[0]["arrivedAtMs"], 1_000);
    assert_eq!(messages[0]["text"], "the command finished");
    assert_eq!(messages[0]["meta"], json!({"pid": 1}));
    assert_eq!(messages[1]["sender"], "r1");
    // The read drained.
    let reply = count(HostRequestPayload { data: json!({}) }).await.unwrap();
    assert_eq!(
        reply,
        json!({ "count": 0, "oldestArrivedAtMs": null, "classes": {} })
    );
    let reply = read(HostRequestPayload { data: json!({}) }).await.unwrap();
    assert_eq!(reply, json!({ "messages": [], "drainedCount": 0 }));
}

/// The read host handler narrows on a filter payload and rejects a
/// malformed one (a silent default would drain everything).
#[tokio::test]
async fn the_read_handler_honors_a_filter_payload() {
    let inbox = Arc::new(SessionInbox::in_memory());
    let mut handlers = HostRequestHandlers::default();
    // The drain hook fires once per read (the daemon's wake-row
    // refresh seam).
    let hook_calls = Arc::new(std::sync::atomic::AtomicUsize::new(0));
    let hook_counter = Arc::clone(&hook_calls);
    inbox.set_read_hook(Arc::new(move |_inbox| {
        hook_counter.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
    }));
    register_inbox_host_handlers(&inbox, &mut handlers);
    inbox.push(
        notice("sleep 1", INBOX_CLASS_BASH_DONE, "a", json!({})),
        1_000,
    );
    inbox.push(
        notice("peer", INBOX_CLASS_AGENT_MESSAGE, "b", json!({})),
        2_000,
    );
    let read = handlers
        .get(INBOX_READ_REQUEST_TYPE)
        .expect("read registered")
        .clone();
    let reply = read(HostRequestPayload {
        data: json!({ "class": INBOX_CLASS_AGENT_MESSAGE, "sender": "peer" }),
    })
    .await
    .unwrap();
    assert_eq!(reply["drainedCount"], 1);
    assert_eq!(reply["messages"][0]["text"], "b");
    // The unmatched message stays for the next read.
    let reply = read(HostRequestPayload { data: json!({}) }).await.unwrap();
    assert_eq!(reply["drainedCount"], 1);
    assert_eq!(reply["messages"][0]["text"], "a");
    // A malformed filter fails the read; nothing drains.
    inbox.push(
        notice("sleep 3", INBOX_CLASS_BASH_DONE, "c", json!({})),
        3_000,
    );
    let error = read(HostRequestPayload {
        data: json!({ "sinceMs": "soon" }),
    })
    .await;
    assert!(error.is_err(), "the malformed filter fails the read");
    assert_eq!(inbox.count().0, 1, "the malformed read drained nothing");
    assert_eq!(
        hook_calls.load(std::sync::atomic::Ordering::SeqCst),
        2,
        "every successful read ran the drain hook; the refused one did not"
    );
}
