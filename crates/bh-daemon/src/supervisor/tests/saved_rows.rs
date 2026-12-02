//! The saved-session catalog rows: the list summary and `list_saved_sessions` row shapes.
use super::*;

/// The saved-session surfaces (the `list --all` summary row and the
/// `list_saved_sessions` catalog row) carry the persisted thinking
/// level: the agents-view Model column renders "model:level" for
/// sessions without a live worker, top-level and subagent alike.
/// TS #2506's `serializeSavedSessionInfo`: the listing arm's bucket
/// attach publishes `deletedDescendantUsage` on the saved row - the
/// agents-view recursive rollup's deleted-descendant term. Absent
/// rows (no tombstoned descendants) carry no field, matching the
/// optional wire shape.
#[test]
fn saved_session_rows_publish_deleted_descendant_usage() {
    let dir = std::env::temp_dir().join(format!("pa-saved-dd-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&dir).unwrap();
    let mut session = crate::session_store::SessionFile::create("/tmp", None, 0);
    let path = dir.join(format!("{}.jsonl", session.session_id()));
    session.set_path(path.clone());
    session.rewrite().unwrap();
    let mut info = crate::session_store::read_session_info(&path).unwrap();
    assert!(
        info.deleted_descendant_usage.is_none(),
        "the file scan never sets the ledger-derived field"
    );
    info.deleted_descendant_usage = Some(crate::session_usage::SessionUsageSummary {
        input_tokens: 1_100,
        output_tokens: 110,
        cost: 0.5,
        cost_breakdown: Some(bh_types::ai::UsageCost {
            input: 0.1.into(),
            output: 0.2.into(),
            cache_read: 0.05.into(),
            cache_write: 0.15.into(),
            total: 0.5.into(),
        }),
    });
    let row = saved_session_row(
        &info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new(),
    );
    assert_eq!(
        row["deletedDescendantUsage"],
        json!({
            "inputTokens": 1_100,
            "outputTokens": 110,
            "cost": 0.5,
            "costBreakdown": {
                "input": 0.1,
                "output": 0.2,
                "cacheRead": 0.05,
                "cacheWrite": 0.15,
                "total": 0.5
            }
        })
    );
    info.deleted_descendant_usage
        .as_mut()
        .expect("the deleted summary")
        .cost_breakdown = None;
    let legacy_row = saved_session_row(
        &info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new(),
    );
    assert_eq!(
        legacy_row["deletedDescendantUsage"],
        json!({ "inputTokens": 1_100, "outputTokens": 110, "cost": 0.5 }),
        "legacy snapshots omit the unknown breakdown rather than publishing null"
    );
    // Absent again: the field never rides as a null.
    info.deleted_descendant_usage = None;
    let row = saved_session_row(
        &info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new(),
    );
    assert!(row.get("deletedDescendantUsage").is_none());
}

/// A catalog row carries the session's own stored factory specs (its local harness store's factory
/// entries), read from disk without a kernel; a session without any carries no field.
#[tokio::test]
async fn saved_session_rows_count_the_sessions_stored_factory_specs() {
    let root = std::env::temp_dir().join(format!("pa-saved-fs-{}", uuid::Uuid::new_v4()));
    let sessions = root.join("sessions");
    std::fs::create_dir_all(&sessions).unwrap();
    let mut session = crate::session_store::SessionFile::create("/tmp", None, 0);
    let path = sessions.join(format!("{}.jsonl", session.session_id()));
    session.set_path(path.clone());
    session.rewrite().unwrap();
    let info = crate::session_store::read_session_info(&path).unwrap();
    let shells = std::collections::HashMap::new();
    let specs = super::sessions::stored_factory_specs(vec![info.clone()])
        .await
        .unwrap();
    assert!(saved_session_row(&info, &shells, &specs)
        .get("factorySpecs")
        .is_none());
    let harness = bh_core::refinement::get_local_harness_state_dir(
        crate::scheduled_jobs::session_artifact_dir(&path, &info.id).as_deref(),
    )
    .unwrap();
    crate::test_support::write_factory_specs(&harness, &["a", "b"]);
    let specs = super::sessions::stored_factory_specs(vec![info.clone()])
        .await
        .unwrap();
    assert_eq!(
        saved_session_row(&info, &shells, &specs)["factorySpecs"],
        json!(2)
    );
    {
        let state_path = bh_core::refinement::get_harness_state_path(&harness);
        let specs = crate::test_support::assert_async_file_read(
            &state_path,
            super::sessions::stored_factory_specs(vec![info.clone()]),
        )
        .await
        .expect("asynchronous factory spec read");
        assert_eq!(
            saved_session_row(&info, &shells, &specs)["factorySpecs"],
            json!(2)
        );
    }
    std::fs::remove_dir_all(&root).unwrap();
}

/// One catalog listing reads each session's harness store once: the streamed rows and the final
/// response share that read, so they publish the same rows.
#[tokio::test]
async fn a_saved_session_listing_reads_each_sessions_harness_store_once() {
    let root = std::env::temp_dir().join(format!("pa-saved-once-{}", uuid::Uuid::new_v4()));
    let sessions = root.join("sessions");
    std::fs::create_dir_all(&sessions).unwrap();
    let mut counters = Vec::new();
    for specs in [&["a"][..], &["a", "b"][..]] {
        let mut session = crate::session_store::SessionFile::create("/tmp", None, 0);
        let path = sessions.join(format!("{}.jsonl", session.session_id()));
        session.set_path(path.clone());
        session.rewrite().unwrap();
        let harness = bh_core::refinement::get_local_harness_state_dir(
            crate::scheduled_jobs::session_artifact_dir(&path, session.session_id()).as_deref(),
        )
        .unwrap();
        crate::test_support::write_factory_specs(&harness, specs);
        counters.push(crate::test_support::count_file_reads(
            &bh_core::refinement::get_harness_state_path(&harness),
        ));
    }
    std::fs::create_dir_all(root.join("agent")).unwrap();
    std::fs::write(
        root.join("agent/settings.json"),
        json!({ "factory": { "enabled": true } }).to_string(),
    )
    .unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: root.join("daemon.sock"),
            agent_dir: root.join("agent"),
        })
        .expect("supervisor"),
    );
    let command = DaemonCommand::ListSavedSessions {
        id: None,
        active_session_id: None,
        cwd: Some("/tmp".to_string()),
        session_dir: Some(sessions.to_string_lossy().to_string()),
        scope: Value::Null,
        limit: None,
        cursor: None,
        rest: Map::new(),
    };
    let (stream, mut frames) = mpsc::channel(64);
    let lines = supervisor
        .handle_saved_session_list(&command, "list", &stream)
        .await;
    drop(stream);
    let reads: Vec<usize> = counters
        .into_iter()
        .map(crate::test_support::FileReadCounter::finish)
        .collect();
    assert_eq!(reads, [1, 1], "one harness read per session per listing");
    let mut streamed = Vec::new();
    while let Some((bundle, _)) = frames.recv().await {
        for frame in bundle {
            if let Outbound::Line(line) = frame {
                if line["type"] == "session_list_item" {
                    streamed.push(line["session"].clone());
                }
            }
        }
    }
    let sessions_served = lines[0]["data"]["sessions"].as_array().unwrap();
    assert_eq!(&streamed, sessions_served);
    let mut specs: Vec<u64> = streamed
        .iter()
        .map(|row| row["factorySpecs"].as_u64().unwrap())
        .collect();
    specs.sort_unstable();
    assert_eq!(specs, [1, 2]);
    std::fs::remove_dir_all(&root).unwrap();
}

/// While the factory stays off (the opt-in gate), the catalog reads no stored factory specs: a
/// session holding specs carries no `factorySpecs`.
#[tokio::test]
async fn a_saved_session_listing_skips_stored_factory_specs_while_the_factory_is_off() {
    let root = std::env::temp_dir().join(format!("pa-saved-off-{}", uuid::Uuid::new_v4()));
    let sessions = root.join("sessions");
    std::fs::create_dir_all(&sessions).unwrap();
    let mut session = crate::session_store::SessionFile::create("/tmp", None, 0);
    let path = sessions.join(format!("{}.jsonl", session.session_id()));
    session.set_path(path.clone());
    session.rewrite().unwrap();
    let harness = bh_core::refinement::get_local_harness_state_dir(
        crate::scheduled_jobs::session_artifact_dir(&path, session.session_id()).as_deref(),
    )
    .unwrap();
    crate::test_support::write_factory_specs(&harness, &["a"]);
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: root.join("daemon.sock"),
            agent_dir: root.join("agent"),
        })
        .expect("supervisor"),
    );
    let command = DaemonCommand::ListSavedSessions {
        id: None,
        active_session_id: None,
        cwd: Some("/tmp".to_string()),
        session_dir: Some(sessions.to_string_lossy().to_string()),
        scope: Value::Null,
        limit: None,
        cursor: None,
        rest: Map::new(),
    };
    let (stream, _frames) = mpsc::channel(64);
    let lines = supervisor
        .handle_saved_session_list(&command, "list", &stream)
        .await;
    let rows = lines[0]["data"]["sessions"].as_array().unwrap();
    assert_eq!(rows.len(), 1);
    assert!(rows[0].get("factorySpecs").is_none(), "{rows:?}");
    std::fs::remove_dir_all(&root).unwrap();
}

#[test]
fn saved_session_rows_carry_the_persisted_thinking_level() {
    let dir = std::env::temp_dir().join(format!("pa-saved-tl-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&dir).unwrap();
    let mut session = crate::session_store::SessionFile::create("/tmp", None, 0);
    let path = dir.join(format!("{}.jsonl", session.session_id()));
    session.set_path(path.clone());
    session.append_model_change("p", "m");
    session.append_thinking_level_change("high");
    session.append_message(&json!({"role": "user", "content": "hi", "timestamp": 1u64}));
    session.rewrite().unwrap();
    let info = crate::session_store::read_session_info(&path).unwrap();
    assert_eq!(info.thinking_level.as_deref(), Some("high"));
    let summary = saved_session_summary(&info);
    assert_eq!(summary["thinkingLevel"], json!("high"));
    assert!(summary["model"].is_null(), "saved rows carry no model");
    let row = saved_session_row(
        &info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new(),
    );
    assert_eq!(row["thinkingLevel"], json!("high"));
    assert_eq!(row["model"], json!({ "provider": "p", "modelId": "m" }));
    // A session file without a persisted level stays bare (a fresh
    // draft, or a model that cannot think).
    let mut draft = crate::session_store::SessionFile::create("/tmp", None, 0);
    let draft_path = dir.join(format!("{}.jsonl", draft.session_id()));
    draft.set_path(draft_path.clone());
    draft.rewrite().unwrap();
    let draft_info = crate::session_store::read_session_info(&draft_path).unwrap();
    assert_eq!(draft_info.thinking_level, None);
    assert!(saved_session_summary(&draft_info)
        .get("thinkingLevel")
        .is_none());
    assert!(saved_session_row(
        &draft_info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new()
    )
    .get("thinkingLevel")
    .is_none());
    let _ = std::fs::remove_dir_all(&dir);
}

/// No billable work stays bare, like TS's undefined serialization.
#[test]
fn saved_session_rows_publish_the_own_usage_summary() {
    let dir = std::env::temp_dir().join(format!("pa-saved-usage-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&dir).unwrap();
    let mut session = crate::session_store::SessionFile::create("/tmp", None, 0);
    let path = dir.join(format!("{}.jsonl", session.session_id()));
    session.set_path(path.clone());
    session.append_message(&json!({
        "role": "assistant", "content": "done", "provider": "p", "model": "m",
        "timestamp": 1u64,
        "usage": {
            "input": 100, "output": 10, "cacheRead": 5, "cacheWrite": 0,
            "totalTokens": 115,
            "cost": { "input": 0.0, "output": 0.25, "cacheRead": 0.0, "cacheWrite": 0.0, "total": 0.25 }
        }
    }));
    session.rewrite().unwrap();
    let info = crate::session_store::read_session_info(&path).unwrap();
    let row = saved_session_row(
        &info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new(),
    );
    assert_eq!(
        row["usage"],
        json!({
            "inputTokens": 105,
            "outputTokens": 10,
            "cost": 0.25,
            "costBreakdown": {
                "input": 0,
                "output": 0.25,
                "cacheRead": 0,
                "cacheWrite": 0,
                "total": 0.25
            }
        })
    );
    let summary = saved_session_summary(&info);
    assert_eq!(
        summary["usage"],
        json!({
            "inputTokens": 105,
            "outputTokens": 10,
            "cost": 0.25,
            "costBreakdown": {
                "input": 0,
                "output": 0.25,
                "cacheRead": 0,
                "cacheWrite": 0,
                "total": 0.25
            }
        })
    );
    // A draft with no billable work stays bare on both surfaces.
    let mut draft = crate::session_store::SessionFile::create("/tmp", None, 0);
    let draft_path = dir.join(format!("{}.jsonl", draft.session_id()));
    draft.set_path(draft_path.clone());
    draft.rewrite().unwrap();
    let draft_info = crate::session_store::read_session_info(&draft_path).unwrap();
    assert!(saved_session_row(
        &draft_info,
        &std::collections::HashMap::new(),
        &std::collections::HashMap::new()
    )
    .get("usage")
    .is_none());
    assert!(saved_session_summary(&draft_info).get("usage").is_none());
    let _ = std::fs::remove_dir_all(&dir);
}

/// The whole catalog row on one fixture that exercises every optional key
/// (name, state, model, thinking level, parent binding, usage): one literal
/// comparison, so any wire change — a key added, renamed, or dropped — fails
/// here first, before any client depends on the new shape.
#[test]
fn saved_session_rows_match_the_catalog_row_golden() {
    let dir = std::env::temp_dir().join(format!("pa-saved-golden-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&dir).unwrap();
    let mut session =
        crate::session_store::SessionFile::create("/repo", Some("/s/parent.jsonl"), 1);
    // The row's id and created timestamp read from the session header: pin
    // both, so the golden stays one literal.
    session.header.id = "golden-session".to_string();
    session.header.timestamp = "2026-09-21T00:00:00.000Z".to_string();
    let path = dir.join("golden-session.jsonl");
    session.set_path(path.clone());
    session.append_session_info("golden name");
    // An assistant message with provider/model later overrides the change,
    // pinning the fold's last-write-wins row.
    session.append_model_change("test-provider", "superb");
    session.append_thinking_level_change("high");
    session.append_session_state("active");
    session.append_message(&json!({
        "role": "user", "content": "fix the login bug", "timestamp": 1_790_000_000_000_u64
    }));
    session.append_message(&json!({
        "role": "assistant",
        "content": [{ "type": "text", "text": "fixed in auth.rs" }],
        "provider": "p", "model": "m", "timestamp": 1_790_000_060_000_u64,
        "usage": {
            "input": 100, "output": 10, "cacheRead": 5, "cacheWrite": 0,
            "totalTokens": 115,
            "cost": { "input": 0.0, "output": 0.25, "cacheRead": 0.0, "cacheWrite": 0.0, "total": 0.25 }
        }
    }));
    session.rewrite().unwrap();

    let info = crate::session_store::read_session_info(&path).unwrap();
    assert_eq!(
        saved_session_row(
            &info,
            &std::collections::HashMap::new(),
            &std::collections::HashMap::new()
        ),
        json!({
            "path": path.to_string_lossy(),
            "id": "golden-session",
            "cwd": "/repo",
            "rlmDepth": 1,
            "created": "2026-09-21T00:00:00.000Z",
            "modified": "2026-09-21T14:14:20.000Z",
            "messageCount": 2,
            "firstMessage": "fix the login bug",
            "state": { "status": "active" },
            "name": "golden name",
            "parentSessionPath": "/s/parent.jsonl",
            "model": { "provider": "p", "modelId": "m" },
            "usage": {
                "inputTokens": 105,
                "outputTokens": 10,
                "cost": 0.25,
                "costBreakdown": {
                    "input": 0,
                    "output": 0.25,
                    "cacheRead": 0,
                    "cacheWrite": 0,
                    "total": 0.25
                }
            },
            "thinkingLevel": "high"
        })
    );
    let _ = std::fs::remove_dir_all(&dir);
}

/// `parentSessionPath` only when one is recorded (TS's `undefined` is omitted), so a
/// non-resident bound session keeps its family edge.
#[test]
fn saved_session_summaries_carry_the_parent_binding() {
    let dir = std::env::temp_dir().join(format!("pa-saved-binding-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&dir).unwrap();
    let mut bound = crate::session_store::SessionFile::create("/tmp", Some("/s/p.jsonl"), 1);
    let bound_path = dir.join(format!("{}.jsonl", bound.session_id()));
    bound.set_path(bound_path.clone());
    bound.append_message(&json!({"role": "user", "content": "hi", "timestamp": 1u64}));
    bound.rewrite().unwrap();
    let bound_info = crate::session_store::read_session_info(&bound_path).unwrap();
    let summary = saved_session_summary(&bound_info);
    assert_eq!(
        (summary.get("parentSessionPath"), summary.get("rlmDepth")),
        (Some(&json!("/s/p.jsonl")), Some(&json!(1)))
    );

    let mut root = crate::session_store::SessionFile::create("/tmp", None, 0);
    let root_path = dir.join(format!("{}.jsonl", root.session_id()));
    root.set_path(root_path.clone());
    root.append_message(&json!({"role": "user", "content": "hi", "timestamp": 1u64}));
    root.rewrite().unwrap();
    let root_info = crate::session_store::read_session_info(&root_path).unwrap();
    let summary = saved_session_summary(&root_info);
    assert_eq!(
        (summary.get("parentSessionPath"), summary.get("rlmDepth")),
        (None, Some(&json!(0)))
    );
    let _ = std::fs::remove_dir_all(&dir);
}
