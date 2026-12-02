//! Shutdown, the kill stop, signals, and the idle passivation / wake routes.
use super::*;

#[tokio::test]
async fn a_create_while_shutting_down_is_refused() {
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    supervisor.shutting_down.store(true, Ordering::SeqCst);
    let create = DaemonCommand::Create {
        id: None,
        session_path: None,
        continue_recent: None,
        no_session: None,
        name: None,
        config: None,
        telemetry_disabled: None,
        runtime_metadata: None,
        lifecycle: None,
        env: None,
        launch_env: None,
        rest: Map::default(),
    };
    let refused = supervisor
        .launch_worker(&create, None, RosterFamilySeedOwner::Registration)
        .await
        .err()
        .expect("the shutting-down supervisor accepted a create");
    assert_eq!(
        refused.to_string(),
        "Supervisor is shutting down",
        "the refusal error: {refused:#}"
    );
}

#[tokio::test]
async fn begin_shutdown_sets_the_accept_exit_after_the_stop_pass() {
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    supervisor.shutting_down.store(true, Ordering::SeqCst);
    assert!(
        !supervisor.accept_exit.load(Ordering::SeqCst),
        "the gate alone must not exit the accept loop"
    );
    supervisor.begin_shutdown().await;
    assert!(
        supervisor.accept_exit.load(Ordering::SeqCst),
        "the completed stop pass must exit the accept loop"
    );
}

/// The stop's only `Err` (tombstone persist) leaves the worker untouched and the kill
/// retryable.
#[tokio::test]
async fn a_failed_stop_persist_gates_the_kill_stop_belt() {
    let dir = tempfile::TempDir::new().unwrap();
    let agent_dir = dir.path().join("agent");
    let sessions_dir = agent_dir.join("sessions");
    std::fs::create_dir_all(&sessions_dir).unwrap();
    let session_file = sessions_dir.join("live-1.jsonl");
    std::fs::write(
        &session_file,
        "{\"type\":\"session\",\"version\":3,\"id\":\"live-1\",\"timestamp\":\"t\",\"cwd\":\"/c\"}\n",
    )
    .unwrap();
    // The live child's artifact partition: a ledger delete's belt
    // would sweep it; the gated belt must leave it in place.
    let artifacts = agent_dir.join("session-artifacts").join("live-1");
    std::fs::create_dir_all(&artifacts).unwrap();
    std::fs::write(artifacts.join("scheduled-jobs.json"), "{}").unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: agent_dir.clone(),
        })
        .expect("supervisor"),
    );
    let descriptor = bh_types::daemon::DaemonWorkerDescriptor {
        version: 1,
        worker_id: "w-live".to_string(),
        pid: 4242,
        process_start_id: None,
        socket_path: "/tmp/none.sock".to_string(),
        recovery_journal_path: "/tmp/none.jsonl".to_string(),
        orphan_process_journal_path: None,
        supervisor_socket_path: "/tmp/none.sock".to_string(),
        authentication_token: "token".to_string(),
        worker_instance_id: None,
        root_active_session_id: "w-live".to_string(),
        owner_client_id: None,
        root_session_id: Some("live-1".to_string()),
        session_file: Some(session_file.to_string_lossy().to_string()),
        session_dir: Some(sessions_dir.to_string_lossy().to_string()),
        telemetry_disabled: None,
        created_at: "t".to_string(),
        updated_at: "t".to_string(),
        lifecycle: DaemonWorkerLifecycle::Ready,
        create_command: bh_types::daemon::DurableDaemonCreateCommand {
            session_path: None,
            no_session: None,
            rest: Map::default(),
        },
        consecutive_failures: 0,
        stop_requested_at: None,
        archive_on_stop: None,
        last_failure_at: None,
        last_error: None,
        rest: Map::default(),
    };
    // The persist target is a directory: the atomic write's rename cannot land there,
    // so the stop never durably starts.
    let persist_target = sessions_dir.join("w.d");
    std::fs::create_dir(&persist_target).unwrap();
    let resident = ResidentWorker::new("w-live".to_string(), descriptor, persist_target);
    supervisor.registry.insert(resident.clone()).await;

    // A ledger-delete kill (delete_subagent's shape: the rest carries
    // the marker, so the plain-kill path owns it).
    let rest = Map::from_iter([
        ("rlmLedgerDelete".to_string(), json!("user")),
        ("rlmChildId".to_string(), json!("child-1")),
    ]);
    supervisor.finish_plain_kill_stop(&resident, &rest).await;

    // The stop never started: the resident stays owned (retryable)
    // and the live child's artifacts survive the belt.
    assert!(
        supervisor.registry.get("w-live").await.is_some(),
        "the stop never durably started, so the worker stays owned"
    );
    assert!(
        artifacts.join("scheduled-jobs.json").is_file(),
        "a belt gated behind a failed stop must not sweep a live child's artifacts"
    );
}

/// The durable intent is already on disk, so the stop proceeds instead of aborting.
#[tokio::test]
async fn an_existing_tombstone_carries_the_stop_past_its_failed_re_write() {
    let dir = tempfile::TempDir::new().unwrap();
    let agent_dir = dir.path().join("agent");
    let sessions_dir = agent_dir.join("sessions");
    std::fs::create_dir_all(&sessions_dir).unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: agent_dir.clone(),
        })
        .expect("supervisor"),
    );
    let descriptor = bh_types::daemon::DaemonWorkerDescriptor {
        version: 1,
        worker_id: "w-live".to_string(),
        pid: 4242,
        process_start_id: None,
        socket_path: "/tmp/none.sock".to_string(),
        recovery_journal_path: "/tmp/none.jsonl".to_string(),
        orphan_process_journal_path: None,
        supervisor_socket_path: "/tmp/none.sock".to_string(),
        authentication_token: "token".to_string(),
        worker_instance_id: None,
        root_active_session_id: "w-live".to_string(),
        owner_client_id: None,
        root_session_id: Some("live-1".to_string()),
        session_file: None,
        session_dir: Some(sessions_dir.to_string_lossy().to_string()),
        telemetry_disabled: None,
        created_at: "t".to_string(),
        updated_at: "t".to_string(),
        lifecycle: DaemonWorkerLifecycle::Ready,
        create_command: bh_types::daemon::DurableDaemonCreateCommand {
            session_path: None,
            no_session: None,
            rest: Map::default(),
        },
        consecutive_failures: 0,
        // The route-side tombstone the plain kill's pre-route persist
        // wrote before the forward.
        stop_requested_at: Some("2026-09-26T00:00:00Z".to_string()),
        archive_on_stop: Some(true),
        last_failure_at: None,
        last_error: None,
        rest: Map::default(),
    };
    // The persist target is a directory: the tombstone's redundant
    // re-write fails (the rename onto a directory cannot land).
    let persist_target = sessions_dir.join("w.d");
    std::fs::create_dir(&persist_target).unwrap();
    let resident = ResidentWorker::new("w-live".to_string(), descriptor, persist_target);
    supervisor.registry.insert(resident.clone()).await;

    supervisor
        .stop_worker(&resident)
        .await
        .expect("the durable tombstone must carry the stop past its failed re-write");

    assert!(
        supervisor.registry.get("w-live").await.is_none(),
        "the stop completed: the worker left the registry"
    );
    assert!(
        resident.route_state().stop_requested(),
        "the stop is intentional"
    );
}

/// The fake worker holds its `shutdown` reply on a test-controlled settle, so a stop
/// pass that does not wait for the flush barrier fails below.
#[tokio::test]
async fn first_signal_drains_a_settling_turn_and_rejects_new_work() {
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    let descriptor: DaemonWorkerDescriptor = serde_json::from_value(serde_json::json!({
        "version": 2,
        "workerId": "w-signal",
        "pid": 0,
        "socketPath": "/tmp/none.sock",
        "recoveryJournalPath": "/tmp/none.jsonl",
        "supervisorSocketPath": "/tmp/none.sock",
        "authenticationToken": "test",
        "rootActiveSessionId": "w-signal",
        "createdAt": "t",
        "updatedAt": "t",
        "lifecycle": "ready",
        "createCommand": {},
        "consecutiveFailures": 0,
    }))
    .expect("descriptor");
    let descriptor_dir = dir.path().join("descriptors");
    std::fs::create_dir_all(&descriptor_dir).unwrap();
    let descriptor_path = descriptor_dir.join("w-signal.descriptor.json");
    let resident = Arc::new(ResidentWorker::new(
        "w-signal".to_string(),
        descriptor,
        descriptor_path.clone(),
    ));
    // The fake worker connection: the routed `shutdown` reply is the flush barrier, held
    // until the test releases the settle. One channel slot is plenty.
    let (cmd_tx, mut cmd_rx) = mpsc::channel::<WorkerRequest>(1);
    resident
        .install_command_channel(resident.begin_connection(), cmd_tx)
        .await;
    let (shutdown_routed_tx, shutdown_routed_rx) = oneshot::channel::<()>();
    let (turn_settled_tx, turn_settled_rx) = oneshot::channel::<()>();
    let (settle_release_tx, settle_release_rx) = oneshot::channel::<()>();
    let pump_resident = Arc::clone(&resident);
    let pump = tokio::spawn(async move {
        let request = cmd_rx.recv().await.expect("the drain routes a command");
        assert_eq!(request.command_type, "shutdown");
        let _ = shutdown_routed_tx.send(());
        settle_release_rx.await.expect("the turn settles first");
        let _ = turn_settled_tx.send(());
        let reply = pump_resident
            .pending
            .lock()
            .await
            .remove(&request.request_id)
            .expect("the routed shutdown holds a reply slot");
        let _ = reply.send(WorkerReply::Typed(crate::protocol::response_success(
            None, "shutdown", None,
        )));
    });
    supervisor.registry.insert(Arc::clone(&resident)).await;
    let mut events = supervisor.events.subscribe();
    let create = DaemonCommand::Create {
        id: None,
        session_path: None,
        continue_recent: None,
        no_session: None,
        name: None,
        config: None,
        telemetry_disabled: None,
        runtime_metadata: None,
        lifecycle: None,
        env: None,
        launch_env: None,
        rest: Map::default(),
    };
    assert!(
        supervisor.begin_signal_drain(),
        "the first signal must start the drain"
    );
    let refused = supervisor
        .launch_worker(&create, None, RosterFamilySeedOwner::Registration)
        .await
        .err()
        .expect("a create during the drain must be rejected");
    assert_eq!(
        refused.to_string(),
        "Supervisor is shutting down",
        "the refusal error: {refused:#}"
    );
    let (routing, closing) = tokio::time::timeout(Duration::from_secs(2), events.recv())
        .await
        .expect("the drain broadcasts daemon_closing")
        .expect("the events channel stays open");
    assert!(
        matches!(routing, ClientRouting::Broadcast),
        "every client learns the closing"
    );
    assert_eq!(
        *closing,
        json!({ "type": "daemon_closing", "reason": "shutdown" })
    );
    tokio::time::timeout(Duration::from_secs(2), shutdown_routed_rx)
        .await
        .expect("the drain routes the worker's shutdown")
        .expect("the routed channel stays open");
    // While the settle is held the pass can never finish, so assert it stays unexited
    // across a polled window: a fire-and-forget drain fails here deterministically,
    // not on one fixed sleep.
    let hold_deadline = std::time::Instant::now() + Duration::from_millis(100);
    while std::time::Instant::now() < hold_deadline {
        assert!(
            !supervisor.accept_exit.load(Ordering::SeqCst),
            "the stop pass must wait for the settling turn"
        );
        tokio::time::sleep(Duration::from_millis(5)).await;
    }
    let _ = settle_release_tx.send(());
    tokio::time::timeout(Duration::from_secs(2), turn_settled_rx)
        .await
        .expect("the turn settles within the drain")
        .expect("the settle channel stays open");
    let deadline = std::time::Instant::now() + Duration::from_secs(5);
    while !supervisor.accept_exit.load(Ordering::SeqCst) {
        assert!(
            std::time::Instant::now() < deadline,
            "the completed stop pass must exit the accept loop"
        );
        tokio::time::sleep(Duration::from_millis(10)).await;
    }
    assert!(
        supervisor.registry.list().await.is_empty(),
        "the drained worker leaves the registry"
    );
    assert!(
        !descriptor_path.exists(),
        "the drained worker's descriptor is retired with it"
    );
    assert!(
        !supervisor.begin_signal_drain(),
        "a second signal while shutting down forces"
    );
    pump.abort();
}

/// A turn-long client route rides TS's 24 h worker-request budget
/// (`WORKER_REQUEST_TIMEOUT_MS`, daemon-supervisor.ts:204), not the
/// invented ten-minute cap: a `prompt_and_wait` whose worker answers a
/// virtual hour later still succeeds.
#[tokio::test(start_paused = true)]
async fn a_prompt_and_wait_route_outlives_the_old_ten_minute_cap() {
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    let descriptor: DaemonWorkerDescriptor = serde_json::from_value(serde_json::json!({
        "version": 2,
        "workerId": "w-longroute",
        "pid": 0,
        "socketPath": "/tmp/none.sock",
        "recoveryJournalPath": "/tmp/none.jsonl",
        "supervisorSocketPath": "/tmp/none.sock",
        "authenticationToken": "test",
        "rootActiveSessionId": "w-longroute",
        "createdAt": "t",
        "updatedAt": "t",
        "lifecycle": "ready",
        "createCommand": {},
        "consecutiveFailures": 0,
    }))
    .expect("descriptor");
    let descriptor_dir = dir.path().join("descriptors");
    std::fs::create_dir_all(&descriptor_dir).unwrap();
    let resident = Arc::new(ResidentWorker::new(
        "w-longroute".to_string(),
        descriptor,
        descriptor_dir.join("w-longroute.descriptor.json"),
    ));
    // The fake worker holds the turn for a virtual hour — past the old
    // ten-minute cap, inside the 24 h worker-request budget.
    let (cmd_tx, mut cmd_rx) = mpsc::channel::<WorkerRequest>(1);
    resident
        .install_command_channel(resident.begin_connection(), cmd_tx)
        .await;
    let pump_resident = Arc::clone(&resident);
    tokio::spawn(async move {
        let request = cmd_rx.recv().await.expect("the route lands the prompt");
        tokio::time::sleep(Duration::from_hours(1)).await;
        let reply = pump_resident
            .pending
            .lock()
            .await
            .remove(&request.request_id)
            .expect("the routed prompt holds a reply slot");
        let _ = reply.send(WorkerReply::Typed(crate::protocol::response_success(
            None,
            "prompt_and_wait",
            None,
        )));
    });
    supervisor.registry.insert(Arc::clone(&resident)).await;
    resident.transition(crate::registry::WorkerTransition::SessionReady);
    let (targeted_tx, _targeted_rx) = tokio::sync::mpsc::channel::<Arc<Value>>(16);
    let attached = subscribers::ClientSubscriptions::new("c".to_string(), targeted_tx);
    let command: DaemonCommand = serde_json::from_value(serde_json::json!({
        "type": "prompt_and_wait",
        "activeSessionId": "w-longroute",
        "message": "go",
    }))
    .expect("command");
    let route = {
        let supervisor = Arc::clone(&supervisor);
        tokio::spawn(async move {
            supervisor
                .route_client_command(
                    &command,
                    "c",
                    &attached,
                    "p-1".to_string(),
                    "prompt_and_wait".to_string(),
                    None,
                )
                .await
        })
    };
    let (lines, stop) = route.await.expect("the route task lives");
    assert!(!stop);
    let line = lines.first().expect("the route answers with one line");
    assert_eq!(line["success"], json!(true));
}

/// Every signal that finds a shutdown already in flight is the force
/// request: the drain's own second signal, a signal racing the
/// shutdown command's gate, and a signal racing an update exit - the
/// last without flipping the gate, so the update's
/// descriptor-preserving exit never becomes a terminal stop pass.
#[tokio::test]
async fn a_signal_during_an_in_flight_shutdown_forces() {
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    assert!(
        supervisor.begin_signal_drain(),
        "the first signal starts the drain"
    );
    assert!(
        !supervisor.begin_signal_drain(),
        "the second signal forces the exit"
    );

    // A client-command shutdown already flipped the gate: a signal
    // racing it forces.
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    supervisor.shutting_down.store(true, Ordering::SeqCst);
    assert!(
        !supervisor.begin_signal_drain(),
        "a signal racing the shutdown command forces"
    );

    // A published accept_exit before the gate: the signal forces without
    // flipping the gate.
    let dir = tempfile::TempDir::new().unwrap();
    let options = SupervisorOptions {
        socket_path: dir.path().join("daemon.sock"),
        agent_dir: dir.path().join("agent"),
    };
    let supervisor = Arc::new(Supervisor::new(options).expect("supervisor"));
    supervisor.accept_exit.store(true, Ordering::SeqCst);
    assert!(
        !supervisor.begin_signal_drain(),
        "a signal racing a published exit forces"
    );
    assert!(
        !supervisor.shutting_down.load(Ordering::SeqCst),
        "a published exit must not become a terminal stop pass"
    );
}

#[tokio::test]
async fn idle_passivation_requires_the_worker_token() {
    let dir = tempfile::TempDir::new().unwrap();
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: agent_dir.clone(),
        })
        .expect("supervisor"),
    );
    // An unknown token answers the authentication failure.
    let response = supervisor
        .handle_worker_idle_passivation("c1", "worker_idle_passivation", "no-such-token", Some(1))
        .await;
    assert!(!response.success);
    assert!(
        response
            .error
            .as_deref()
            .unwrap_or("")
            .contains("authentication failed"),
        "the unauthenticated ask is refused: {response:?}"
    );
}

#[tokio::test]
async fn idle_passivation_refuses_a_client_owned_worker() {
    // The owner refusal (TS `canEvictWorker`'s `hasOwnerClient` arm):
    // ownership alone carries it (TS `clientOwned: noSession`). An
    // unowned root passes this gate; with a route in flight, its ask
    // defers instead of stopping the worker underneath it (the e2e
    // drives the pass side end to end).
    let dir = tempfile::TempDir::new().unwrap();
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: agent_dir.clone(),
        })
        .expect("supervisor"),
    );
    let descriptor = bh_types::daemon::DaemonWorkerDescriptor {
        version: 1,
        worker_id: "w-owned".to_string(),
        pid: 4242,
        process_start_id: None,
        socket_path: "/tmp/none.sock".to_string(),
        recovery_journal_path: "/tmp/none.jsonl".to_string(),
        orphan_process_journal_path: None,
        supervisor_socket_path: "/tmp/none.sock".to_string(),
        authentication_token: "owned-token".to_string(),
        worker_instance_id: None,
        root_active_session_id: "w-owned".to_string(),
        owner_client_id: Some("client-1".to_string()),
        root_session_id: Some("root-1".to_string()),
        session_file: None,
        session_dir: None,
        telemetry_disabled: None,
        created_at: "t".to_string(),
        updated_at: "t".to_string(),
        lifecycle: DaemonWorkerLifecycle::Ready,
        create_command: bh_types::daemon::DurableDaemonCreateCommand {
            session_path: None,
            no_session: None,
            rest: Map::default(),
        },
        consecutive_failures: 0,
        stop_requested_at: None,
        archive_on_stop: None,
        last_failure_at: None,
        last_error: None,
        rest: Map::default(),
    };
    let idle = bh_types::daemon::DaemonWorkerDescriptor {
        worker_id: "w-idle".to_string(),
        authentication_token: "idle-token".to_string(),
        owner_client_id: None,
        ..descriptor.clone()
    };
    let resident = ResidentWorker::new("w-owned".to_string(), descriptor, dir.path().join("w.d"));
    supervisor.registry.insert(resident).await;
    let response = supervisor
        .handle_worker_idle_passivation("c1", "worker_idle_passivation", "owned-token", Some(1))
        .await;
    assert!(!response.success);
    assert!(
        response
            .error
            .as_deref()
            .unwrap_or("")
            .contains("client-owned worker"),
        "the client-owned worker's ask is refused: {response:?}"
    );
    // The eviction fence (TS `withEvictionFence`): a request in flight
    // when the ask arrives defers the passivation — no stop, no
    // tombstone — and the same ask stops the worker once the route
    // drains.
    let resident = ResidentWorker::new("w-idle".to_string(), idle, dir.path().join("w-idle.d"));
    supervisor.registry.insert(resident.clone()).await;
    let in_flight = Arc::clone(&resident.inflight).try_acquire_owned().unwrap();
    supervisor
        .handle_worker_idle_passivation("c3", "worker_idle_passivation", "idle-token", None)
        .await;
    assert!(
        supervisor.registry.get("w-idle").await.is_some(),
        "the deferred ask never stopped the worker"
    );
    assert!(
        resident.descriptor.lock().await.stop_requested_at.is_none(),
        "the deferred ask left no stop tombstone on the live worker"
    );
    drop(in_flight);
    supervisor
        .handle_worker_idle_passivation("c4", "worker_idle_passivation", "idle-token", None)
        .await;
    assert!(
        supervisor.registry.get("w-idle").await.is_none(),
        "the drained worker's ask stops it"
    );
}

#[tokio::test]
async fn a_passivated_row_prompt_joins_an_already_hosting_resident() {
    let dir = tempfile::TempDir::new().unwrap();
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    // The child's file lives in the session-artifacts tree: the saved-session catalog
    // never resolves it, so the wake falls to the roster row.
    let artifacts = agent_dir.join("session-artifacts").join("child-1");
    std::fs::create_dir_all(&artifacts).unwrap();
    let session_file = artifacts.join("child-1.jsonl");
    std::fs::write(
        &session_file,
        "{\"type\":\"session\",\"version\":3,\"id\":\"child-1\",\"timestamp\":\"t\",\"cwd\":\"/c\"}\n",
    )
    .unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: agent_dir.clone(),
        })
        .expect("supervisor"),
    );
    // The passive roster row: the active-session id the stripped routing
    // left and the durable session file.
    supervisor.roster.lock().unwrap().write_seeded(
        json!({
            "agentId": "sub-passive-1",
            "type": "subagent",
            "name": "child-1",
            "activeSessionId": "passive-routing-1",
            "sessionFile": session_file.to_string_lossy(),
            "status": "done",
        }),
        false,
    );
    // The concurrent revival's resident: already hosting the row's file.
    let descriptor = bh_types::daemon::DaemonWorkerDescriptor {
        version: 1,
        worker_id: "w-revived".to_string(),
        pid: 4243,
        process_start_id: None,
        socket_path: "/tmp/none.sock".to_string(),
        recovery_journal_path: "/tmp/none.jsonl".to_string(),
        orphan_process_journal_path: None,
        supervisor_socket_path: "/tmp/none.sock".to_string(),
        authentication_token: "token".to_string(),
        worker_instance_id: None,
        root_active_session_id: "w-revived".to_string(),
        owner_client_id: None,
        root_session_id: Some("child-1".to_string()),
        session_file: Some(session_file.to_string_lossy().into_owned()),
        session_dir: Some(artifacts.to_string_lossy().into_owned()),
        telemetry_disabled: None,
        created_at: "t".to_string(),
        updated_at: "t".to_string(),
        lifecycle: DaemonWorkerLifecycle::Ready,
        create_command: bh_types::daemon::DurableDaemonCreateCommand {
            session_path: None,
            no_session: None,
            rest: Map::default(),
        },
        consecutive_failures: 0,
        stop_requested_at: None,
        archive_on_stop: None,
        last_failure_at: None,
        last_error: None,
        rest: Map::default(),
    };
    let resident = ResidentWorker::new("w-revived".to_string(), descriptor, artifacts.join("w.d"));
    supervisor
        .registry
        .insert(std::sync::Arc::clone(&resident))
        .await;
    let before = supervisor.registry.list().await.len();
    // The wake: the roster row resolves, the reuse arm finds the hosting
    // resident, and NO second launch runs.
    let route = supervisor.wake_saved_session("passive-routing-1").await;
    match route {
        super::routing::WakeRoute::Woken(woken) => {
            assert!(
                std::sync::Arc::ptr_eq(&woken, &resident),
                "the wake must join the already-hosting resident"
            );
        }
        super::routing::WakeRoute::Fallthrough(message) => {
            panic!("expected a woken resident, got the fallthrough: {message}");
        }
    }
    assert_eq!(
        supervisor.registry.list().await.len(),
        before,
        "the reuse arm must not launch a second worker"
    );
}

#[tokio::test]
async fn a_passivated_row_prompt_with_no_rival_falls_through_the_failed_launch() {
    let dir = tempfile::TempDir::new().unwrap();
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).unwrap();
    let artifacts = agent_dir.join("session-artifacts").join("child-2");
    std::fs::create_dir_all(&artifacts).unwrap();
    let session_file = artifacts.join("child-2.jsonl");
    std::fs::write(
        &session_file,
        "{\"type\":\"session\",\"version\":3,\"id\":\"child-2\",\"timestamp\":\"t\",\"cwd\":\"/c\"}\n",
    )
    .unwrap();
    let supervisor = Arc::new(
        Supervisor::new(SupervisorOptions {
            socket_path: dir.path().join("daemon.sock"),
            agent_dir: agent_dir.clone(),
        })
        .expect("supervisor"),
    );
    supervisor.roster.lock().unwrap().write_seeded(
        json!({
            "agentId": "sub-passive-2",
            "type": "subagent",
            "name": "child-2",
            "activeSessionId": "passive-routing-2",
            "sessionFile": session_file.to_string_lossy(),
            "status": "done",
        }),
        false,
    );
    // The launch gate: any launch is refused (a deterministic stand-in
    // for the race's losing launch).
    supervisor.shutting_down.store(true, Ordering::SeqCst);
    let route = supervisor.wake_saved_session("passive-routing-2").await;
    match route {
        super::routing::WakeRoute::Fallthrough(message) => {
            assert!(
                message.contains("shutting down") || message.contains("Unknown active session"),
                "the failed launch must surface, got: {message}"
            );
        }
        super::routing::WakeRoute::Woken(woken) => {
            panic!(
                "expected a fallthrough, got a woken resident: {:?}",
                woken.worker_id
            );
        }
    }
}
