//! `close_children` and delete: the running child is stopped, and a failed stop or
//! delete leaves it tracked.
use super::ledger_edges::{cancelled_lines, returned_children, seeded_parent_recorder};
use super::*;

/// `close_children`: every tracked child is stopped through the supervisor — a plain stop, no
/// delete marker; the registry empties, and no terminal notice is owed.
#[tokio::test]
async fn close_children_stops_the_child_and_clears_the_roster() {
    let (follow_up_tx, mut follow_up_rx) = mpsc::unbounded_channel();
    // A long idle keeps the child mid-run while the close fires, so the
    // settle watcher is parked instead of raced.
    let (sessions, mut kill_rx) =
        sessions_with_fake_supervisor(follow_up_tx, 10_000, FakeKill::Success, FakeChild::Healthy)
            .await;
    spawn_child(&sessions).await;
    sessions.notify_turn_done();
    one_running_child(&sessions).await;

    sessions
        .close_children(ChildCloseReason::Killed)
        .await
        .expect("close children");

    // The stop carried no delete marker: the spawn edge survives (TS
    // `closeSessionOnce` archives; only `recordRlmSubagentDeletion`
    // tombstones).
    let kill = kill_rx
        .recv()
        .await
        .expect("the close must stop the child through the supervisor");
    assert_eq!(kill["type"], "kill");
    assert!(
        !kill.to_string().contains("rlmLedgerDelete"),
        "the replacement close is a stop, not a delete"
    );
    let entries = sessions.list_subagents().await.expect("child roster");
    assert!(
        entries.is_empty(),
        "the closed child stays listed: {entries:?}"
    );
    let extra = tokio::time::timeout(Duration::from_millis(300), follow_up_rx.recv()).await;
    assert!(extra.is_err(), "a closed child must not deliver a notice");
}

#[tokio::test]
async fn close_children_treats_an_already_gone_child_as_a_no_op() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let (sessions, _kill_rx) = sessions_with_fake_supervisor(
        follow_up_tx,
        10_000,
        FakeKill::UnknownSession,
        FakeChild::Healthy,
    )
    .await;
    spawn_child(&sessions).await;
    sessions.notify_turn_done();
    one_running_child(&sessions).await;

    sessions
        .close_children(ChildCloseReason::Killed)
        .await
        .expect("an already-gone child must not fail the close");

    let entries = sessions.list_subagents().await.expect("child roster");
    assert!(
        entries.is_empty(),
        "the gone child stays listed: {entries:?}"
    );
}

#[tokio::test]
async fn close_children_keeps_a_failed_child_tracked() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let (sessions, _kill_rx) =
        sessions_with_fake_supervisor(follow_up_tx, 10_000, FakeKill::Failure, FakeChild::Healthy)
            .await;
    spawn_child(&sessions).await;
    sessions.notify_turn_done();
    one_running_child(&sessions).await;

    let error = sessions
        .close_children(ChildCloseReason::Killed)
        .await
        .expect_err("a real close failure must propagate");
    assert!(
        format!("{error:#}").contains("kill refused"),
        "the close error must surface the kill failure: {error:#}"
    );

    let entries = sessions.list_subagents().await.expect("child roster");
    assert_eq!(entries.len(), 1, "the failed child stays tracked for retry");
}

/// A failed close must not poison the cancel record (PR #3680 review
/// finding): a real kill failure undoes the pre-kill settle, so the
/// still-live child stays `running` on the roster and a later successful
/// stop still records the parent -> child cancel edge (the failed attempt
/// never reached the recorder's dedup).
#[tokio::test]
async fn a_failed_close_leaves_the_child_running_and_can_still_record_its_cancel() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let (sessions, _kill_rx) =
        sessions_with_fake_supervisor(follow_up_tx, 10_000, FakeKill::Failure, FakeChild::Healthy)
            .await;
    let (recorder, ledger_path, _dir) = seeded_parent_recorder();
    sessions.set_semantic_edges(Some(recorder));
    let handle = spawn_child(&sessions).await;
    sessions.notify_turn_done();
    one_running_child(&sessions).await;

    let error = sessions
        .close_children(ChildCloseReason::Killed)
        .await
        .expect_err("a real close failure must propagate");
    assert!(
        format!("{error:#}").contains("kill refused"),
        "the close error must surface the kill failure: {error:#}"
    );

    // The kill never landed, so the pre-kill settle is undone: the
    // still-live child is not misreported cancelled.
    let entries = sessions.list_subagents().await.expect("child roster");
    assert_eq!(entries.len(), 1, "the failed child stays tracked for retry");
    assert_eq!(
        entries[0].status, "running",
        "a failed close must not mark the still-live child cancelled: {entries:?}"
    );
    assert!(
        cancelled_lines(&ledger_path).is_empty(),
        "a failed close records no cancel edge: {:?}",
        cancelled_lines(&ledger_path)
    );

    // A later successful stop still records the edge: the failed attempt
    // did not burn the at-most-once claim.
    assert!(sessions.cancel_child_run(&handle.rlm_child_id).await);
    assert_eq!(
        cancelled_lines(&ledger_path),
        vec![(
            "parent-lead".to_string(),
            "child-file".to_string(),
            "parent-request-1".to_string(),
            ChildCancelledReason::UserCancel
        )],
        "the retry records the cancel edge the failed close could not"
    );
}

/// A delete-killed live run never records a clean return beside its cancel
/// line (PR #3680 review finding, the delete twin of the close case): the
/// delete settles the row `cancelled` before its kill, so a settle watcher
/// that wakes inside the delete's in-flight window cannot refresh the
/// killed run back to `done` and append a `child_returned` after the cancel
/// line.
#[tokio::test]
async fn a_deleted_live_child_never_records_a_clean_return() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let child_subagents = Arc::new(FakeChildSubagents::default());
    // A live grandchild holds the watcher's wait slice open until the test
    // releases it inside the delete's in-flight window.
    child_subagents.running.store(true, Ordering::SeqCst);
    let (sessions, mut kill_rx) = sessions_with_fake_child_subagents(
        follow_up_tx,
        100,
        FakeKill::SuccessAfterMs(2_000),
        FakeChild::Healthy,
        Arc::clone(&child_subagents),
    )
    .await;
    let (recorder, ledger_path, _dir) = seeded_parent_recorder();
    sessions.set_semantic_edges(Some(recorder));
    let (hook_tx, mut hook_rx) = mpsc::unbounded_channel();
    sessions.set_settle_hook(Arc::new(move || {
        let _ = hook_tx.send(());
    }));
    let handle = spawn_child(&sessions).await;
    // The child committed one request before the delete cut it short (its
    // own ledger carries the line the parent's return recording reads).
    std::fs::create_dir_all(&handle.session_dir).expect("child session dir");
    let mut child_ledger = String::new();
    child_ledger.push_str("{\"type\":\"session_registered\",\"session_id\":\"child-file\"}");
    child_ledger.push('\n');
    child_ledger.push_str("{\"type\":\"request_finished\",\"request_id\":\"child-request-1\"}");
    child_ledger.push('\n');
    std::fs::write(
        Path::new(&handle.session_dir).join("semantic-edges.jsonl"),
        child_ledger,
    )
    .expect("write the child ledger");
    sessions.notify_turn_done();
    // Wait until the watcher is provably parked inside its held quiescence
    // wait (the fake counts them), never on one still starting.
    let parked = Instant::now() + Duration::from_secs(10);
    while child_subagents.quiescent_waits.load(Ordering::SeqCst) == 0 {
        assert!(
            Instant::now() < parked,
            "the watcher never parked in its wait slice"
        );
        tokio::time::sleep(Duration::from_millis(20)).await;
    }

    // The delete reads the live row (and settles it `cancelled`) before it
    // sends the kill; the kill answers only after its delay. Waiting for
    // the kill therefore proves the pre-kill settle landed, and releasing
    // the parked watcher now puts its refresh inside the delete's window.
    let delete_sessions = sessions.clone();
    let child_id = handle.rlm_child_id.clone();
    let delete = tokio::spawn(async move { delete_sessions.delete_subagent(child_id).await });
    let kill = kill_rx.recv().await.expect("the delete reaches the kill");
    assert_eq!(kill["type"], "kill");
    child_subagents.running.store(false, Ordering::SeqCst);
    // The watcher parks while the delete owns the terminal edge (the kill
    // window holds the `retiring` mark), so the hook fires exactly once:
    // the delete's own `finish_retirement`. A watcher that ran its settle
    // tail into the window would fire here too and deliver the terminal
    // notice before the delete's cancel overwrites the verdict.
    tokio::time::timeout(Duration::from_secs(15), hook_rx.recv())
        .await
        .expect("the delete fires the settle hook")
        .expect("hook channel open");
    assert!(
        hook_rx.try_recv().is_err(),
        "the watcher must not fire the settle hook inside the delete's kill window"
    );
    delete
        .await
        .expect("the delete task joins")
        .expect("delete the running child");

    assert_eq!(
        cancelled_lines(&ledger_path),
        vec![(
            "parent-lead".to_string(),
            "child-file".to_string(),
            "parent-request-1".to_string(),
            ChildCancelledReason::ParentDelete
        )],
        "the delete's kill records the cancel line"
    );
    assert!(
        returned_children(&ledger_path).is_empty(),
        "a deleted live child never records a child_returned line: {:?}",
        returned_children(&ledger_path)
    );
}

/// A failed delete must not poison the cancel record (PR #3680 review
/// finding): the pre-kill settle is undone on a real kill failure, so the
/// still-live child stays `running` and a later confirmed cancel still
/// records the parent -> child edge.
#[tokio::test]
async fn a_failed_delete_leaves_the_child_running_and_can_still_record_its_cancel() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let (sessions, _kill_rx) =
        sessions_with_fake_supervisor(follow_up_tx, 10_000, FakeKill::Failure, FakeChild::Healthy)
            .await;
    let (recorder, ledger_path, _dir) = seeded_parent_recorder();
    sessions.set_semantic_edges(Some(recorder));
    let handle = spawn_child(&sessions).await;

    let error = sessions
        .delete_subagent(handle.rlm_child_id.clone())
        .await
        .expect_err("a real delete failure must propagate");
    assert!(
        format!("{error:#}").contains("kill refused"),
        "the delete error must surface the kill failure: {error:#}"
    );

    // The kill never landed, so the pre-kill settle is undone: the
    // still-live child is not misreported cancelled.
    let entries = sessions.list_subagents().await.expect("child roster");
    assert_eq!(entries.len(), 1, "the failed child stays tracked for retry");
    assert_eq!(
        entries[0].status, "running",
        "a failed delete must not mark the still-live child cancelled: {entries:?}"
    );
    assert!(
        cancelled_lines(&ledger_path).is_empty(),
        "a failed delete records no cancel edge: {:?}",
        cancelled_lines(&ledger_path)
    );

    // A later confirmed stop still records the edge: the failed attempt
    // did not burn the at-most-once claim.
    assert!(sessions.cancel_child_run(&handle.rlm_child_id).await);
    assert_eq!(
        cancelled_lines(&ledger_path),
        vec![(
            "parent-lead".to_string(),
            "child-file".to_string(),
            "parent-request-1".to_string(),
            ChildCancelledReason::UserCancel
        )],
        "the retry records the cancel edge the failed delete could not"
    );
}

/// A failed delete leaves the child watched (PR #3680 review finding): the
/// delete mark is cleared, so the watcher survives and the still-live run's
/// later natural settle still lands its return edge.
#[tokio::test]
async fn a_failed_delete_leaves_the_child_watched_and_its_later_return_able_to_land() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let child_subagents = Arc::new(FakeChildSubagents::default());
    // A live grandchild keeps the run unsettled (and so its watcher alive)
    // until the test releases it.
    child_subagents.running.store(true, Ordering::SeqCst);
    let (sessions, _kill_rx) = sessions_with_fake_child_subagents(
        follow_up_tx,
        100,
        FakeKill::Failure,
        FakeChild::Healthy,
        Arc::clone(&child_subagents),
    )
    .await;
    let (recorder, ledger_path, _dir) = seeded_parent_recorder();
    sessions.set_semantic_edges(Some(recorder));
    let handle = spawn_child(&sessions).await;
    // The child committed one request: the return recording reads it from
    // the child's own ledger.
    std::fs::create_dir_all(&handle.session_dir).expect("child session dir");
    let mut child_ledger = String::new();
    child_ledger.push_str("{\"type\":\"session_registered\",\"session_id\":\"child-file\"}");
    child_ledger.push('\n');
    child_ledger.push_str("{\"type\":\"request_finished\",\"request_id\":\"child-request-1\"}");
    child_ledger.push('\n');
    std::fs::write(
        Path::new(&handle.session_dir).join("semantic-edges.jsonl"),
        child_ledger,
    )
    .expect("write the child ledger");
    sessions.notify_turn_done();
    one_running_child(&sessions).await;

    let error = sessions
        .delete_subagent(handle.rlm_child_id.clone())
        .await
        .expect_err("a real delete failure must propagate");
    assert!(
        format!("{error:#}").contains("kill refused"),
        "the delete error must surface the kill failure: {error:#}"
    );

    // The child finishes naturally afterwards: its watcher is still live,
    // so the return edge lands instead of being dropped by a stale mark.
    child_subagents.running.store(false, Ordering::SeqCst);
    let deadline = Instant::now() + Duration::from_secs(10);
    while returned_children(&ledger_path).is_empty() {
        assert!(
            Instant::now() < deadline,
            "the settled child never recorded its return: {:?}",
            returned_children(&ledger_path)
        );
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    assert_eq!(
        returned_children(&ledger_path),
        vec!["child-file".to_string()],
        "the failed delete must not drop the child's terminal edge"
    );
}

/// A run that settles inside a failed delete's kill window must not lose
/// its return edge (PR #3680 review finding): the watcher parks while the
/// kill is pending, so the refused kill leaves it alive to settle the run
/// normally once the mark clears. A watcher that ran its settle tail into
/// the window would exit before the failure lands, stranding a settled row
/// with no watcher and no ledger line.
#[tokio::test]
async fn a_child_settling_inside_a_failed_deletes_kill_window_still_lands_its_return() {
    let (follow_up_tx, _follow_up_rx) = mpsc::unbounded_channel();
    let child_subagents = Arc::new(FakeChildSubagents::default());
    // A live grandchild holds the watcher's wait slice open until the test
    // releases it inside the delete's in-flight kill window.
    child_subagents.running.store(true, Ordering::SeqCst);
    let (sessions, mut kill_rx) = sessions_with_fake_child_subagents(
        follow_up_tx,
        100,
        FakeKill::FailureAfterMs(1_500),
        FakeChild::Healthy,
        Arc::clone(&child_subagents),
    )
    .await;
    let (recorder, ledger_path, _dir) = seeded_parent_recorder();
    sessions.set_semantic_edges(Some(recorder));
    let handle = spawn_child(&sessions).await;
    // The child committed one request: the return recording reads it from
    // the child's own ledger.
    std::fs::create_dir_all(&handle.session_dir).expect("child session dir");
    let mut child_ledger = String::new();
    child_ledger.push_str("{\"type\":\"session_registered\",\"session_id\":\"child-file\"}");
    child_ledger.push('\n');
    child_ledger.push_str("{\"type\":\"request_finished\",\"request_id\":\"child-request-1\"}");
    child_ledger.push('\n');
    std::fs::write(
        Path::new(&handle.session_dir).join("semantic-edges.jsonl"),
        child_ledger,
    )
    .expect("write the child ledger");
    sessions.notify_turn_done();
    // Wait until the watcher is provably parked inside its held quiescence
    // wait (the fake counts them), never on one still starting.
    let parked = Instant::now() + Duration::from_secs(10);
    while child_subagents.quiescent_waits.load(Ordering::SeqCst) == 0 {
        assert!(
            Instant::now() < parked,
            "the watcher never parked in its wait slice"
        );
        tokio::time::sleep(Duration::from_millis(20)).await;
    }

    // The delete sets `retiring` and sends the kill; the fake holds its
    // refusal, so releasing the watcher now puts its refresh inside the
    // delete's kill window: the run settles while the kill is pending.
    let delete_sessions = sessions.clone();
    let child_id = handle.rlm_child_id.clone();
    let delete = tokio::spawn(async move { delete_sessions.delete_subagent(child_id).await });
    let kill = kill_rx.recv().await.expect("the delete reaches the kill");
    assert_eq!(kill["type"], "kill");
    child_subagents.running.store(false, Ordering::SeqCst);

    let error = delete
        .await
        .expect("the delete task joins")
        .expect_err("the refused kill must fail the delete");
    assert!(
        format!("{error:#}").contains("kill refused"),
        "the delete error must surface the kill failure: {error:#}"
    );
    assert!(
        cancelled_lines(&ledger_path).is_empty(),
        "a failed delete records no cancel edge: {:?}",
        cancelled_lines(&ledger_path)
    );

    // The watcher survived the window (it parked instead of running its
    // tail into it), so the run's natural settle still lands its return
    // edge. A watcher that exited inside the window would leave this line
    // forever absent.
    let deadline = Instant::now() + Duration::from_secs(10);
    while returned_children(&ledger_path).is_empty() {
        assert!(
            Instant::now() < deadline,
            "a run settling inside a failed delete's kill window never recorded its return: {:?}",
            returned_children(&ledger_path)
        );
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    assert_eq!(
        returned_children(&ledger_path),
        vec!["child-file".to_string()],
        "the parked watcher settles the run once the delete fails"
    );
}
