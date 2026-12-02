//! Worker lifecycle: the launch/probe/connect plumbing for new workers
//! and the stop, kill, retire, and tombstone passes for resident ones.

use super::launch_budget::WORKER_CONNECT_BACKOFF_MS;
use super::launch_budget::{
    DEFAULT_WORKER_CONNECT_TIMEOUT_MS, WORKER_CONNECT_PROBE_MS, WORKER_CONNECT_TIMEOUT_ENV,
};
use super::routing::route_timeout_ms;
use super::{
    anyhow, json, persist_worker, socket, Arc, Context, Duration, Map, Path, ResidentWorker,
    Result, RouteAdmission, Supervisor, Value, WorkerTransition,
};
use crate::protocol::{response_failure, response_success, DaemonResponse};

/// Which admission path publishes a fresh worker's passive family.
pub(crate) enum RosterFamilySeedOwner {
    Create,
    Registration,
}

impl Supervisor {
    /// Persist a resident's descriptor on a path that proceeds either way: a
    /// failed write is logged, since the in-memory state stays authoritative
    /// until the next persist.
    pub(crate) fn persist_descriptor_logged(
        &self,
        resident: &ResidentWorker,
        descriptor: &crate::descriptor::WorkerDescriptor,
    ) {
        if let Err(error) = persist_worker(&resident.descriptor_path, descriptor) {
            self.log_line(&format!(
                "failed to persist the descriptor of worker {}: {error:#}",
                resident.worker_id
            ));
        }
    }

    /// Complete a tombstoned stop for a worker encountered at adoption: adoption
    /// finishes the stop, never adopts the worker as healthy. The `archive_on_stop`
    /// variant rides it: the kill stop is irreversible; the per-session stop keeps
    /// the session resumable.
    pub(super) async fn finish_tombstoned_stop(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        alive: bool,
    ) {
        let kill_stop = resident.descriptor.lock().await.archive_on_stop == Some(true);
        if alive {
            // The worker outlived the stop: connect and forward the ORIGINAL stop intent —
            // kill for the kill stop, shutdown for the resumable stop. A failed connect
            // degrades to the finalize below.
            resident.transition(WorkerTransition::RequestStop);
            // TS stopWorker(force) bounds the graceful IPC leg to one
            // second before process escalation. Auth and stop share that
            // budget: the ordinary route's 30s timeout begins only AFTER
            // auth and cannot bound a silent listener in the auth phase.
            let deadline = tokio::time::Instant::now() + Duration::from_secs(1);
            if matches!(
                self.connect_worker_for_stop(resident, deadline).await,
                Ok(())
            ) {
                let command = if kill_stop { "kill" } else { "shutdown" };
                let remaining_ms = deadline
                    .saturating_duration_since(tokio::time::Instant::now())
                    .as_millis() as u64;
                if remaining_ms > 0 {
                    let _ = self
                        .route_command_typed(
                            resident,
                            command,
                            json!({}),
                            remaining_ms,
                            RouteAdmission::SupervisorInternal,
                        )
                        .await;
                }
            }
        }
        // TS `scheduleWorkerStopFinalization`: the interrupted stop's
        // cleanup re-runs instead of a relaunch, honoring the variant.
        if kill_stop {
            // The descriptor survives an unsettled finalize; a settled stop still dies
            // only with a provably-gone process — the settle is not a death certificate.
            let settled = self.finalize_worker_stop(resident, None).await;
            if settled {
                if self.retire_worker_after_stop(resident, false).await {
                    self.log_line(&format!(
                        "finished the tombstoned stop of session worker {}",
                        resident.worker_id
                    ));
                }
            } else {
                self.log_line(&format!(
                    "tombstoned stop of session worker {} not settled; descriptor kept",
                    resident.worker_id
                ));
            }
        } else {
            // The per-session stop's durable half is the ephemeral schedule cancel (the
            // session stays resumable), and the descriptor dies only with a provably-gone
            // process. Only an owned (ephemeral) stop cancels its tree — a resident RLM
            // child's preserved jobs must survive a parent's stop-driven death.
            if resident.descriptor.lock().await.owner_client_id.is_some() {
                self.finalize_owned_stop(resident).await;
            }
            if self.retire_worker_after_stop(resident, false).await {
                self.log_line(&format!(
                    "finished the tombstoned per-session stop of session worker {}",
                    resident.worker_id
                ));
            }
        }
    }

    /// Persist one subagent deletion (TS `recordRlmSubagentDeletion`): the ledger delete record is
    /// the topology tombstone, the display file a status tombstone. The transcript stays;
    /// live-edge reads drop tombstones, so the row disappears from rosters.
    pub(super) async fn tombstone_rlm_child(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        child_id: Option<&str>,
        reason: crate::rlm_ledger::RlmLedgerDeleteReason,
    ) -> Result<()> {
        let (session_file, session_dir, child_id) = {
            let descriptor = resident.descriptor.lock().await;
            let session_file = descriptor
                .session_file
                .clone()
                .ok_or_else(|| anyhow!("deleted RLM subagent has no session file"))?;
            let session_dir = descriptor
                .create_command
                .rest
                .get("sessionDir")
                .and_then(Value::as_str)
                .map_or_else(
                    || {
                        Path::new(&session_file)
                            .parent()
                            .map_or_default(|dir| dir.to_string_lossy().to_string())
                    },
                    str::to_string,
                );
            (
                session_file,
                session_dir,
                child_id.map(str::to_string).or_else(|| {
                    descriptor
                        .create_command
                        .rest
                        .get("rlmChildId")
                        .and_then(Value::as_str)
                        .map(str::to_string)
                }),
            )
        };
        let Some(child_id) = child_id else {
            anyhow::bail!("deleted RLM subagent is missing its child id");
        };
        let ledger = self
            .rlm_spawn_ledger_for(None)
            .await
            .with_context(|| "resolve the spawn ledger sessions dir".to_string())?;
        ledger
            .append_delete(&child_id, &session_file, reason)
            .with_context(|| format!("tombstone RLM subagent {child_id}"))?;
        // The display tombstone keeps the child's identity for hydration retries;
        // best-effort because the ledger tombstone is the authority.
        let display = crate::rlm_ledger::read_rlm_subagent_display(Path::new(&session_dir));
        let tombstone = crate::rlm_ledger::RlmSubagentDisplayEntry {
            type_tag: "rlm_subagent".to_string(),
            child_id: child_id.clone(),
            session_name: display
                .as_ref()
                .map_or_default(|entry| entry.session_name.clone()),
            session_dir,
            session_file: display
                .as_ref()
                .map_or_else(|| session_file.clone(), |entry| entry.session_file.clone()),
            rlm_parent_node_id: display
                .as_ref()
                .and_then(|entry| entry.rlm_parent_node_id.clone()),
            prompt: display.as_ref().and_then(|entry| entry.prompt.clone()),
            spawn_code: display.as_ref().and_then(|entry| entry.spawn_code.clone()),
            model: display.as_ref().and_then(|entry| entry.model.clone()),
            status: "deleted".to_string(),
            created_at: display.as_ref().map_or(0, |entry| entry.created_at),
        };
        if let Err(error) = crate::rlm_ledger::write_rlm_subagent_display(&tombstone) {
            self.log_line(&format!(
                "failed to reconcile display entry for tombstoned RLM subagent {child_id}: {error:#}"
            ));
        }
        Ok(())
    }

    /// The plain kill's stop aftermath, run on every route outcome: TS's root-kill block wraps
    /// the forward in a `finally`, so a hung worker still completes the stop. The stop's only
    /// `Err` is the tombstone persist, so the worker stays untouched and the kill retryable.
    pub(super) async fn finish_plain_kill_stop(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        rest: &Map<String, Value>,
    ) {
        if let Err(error) = self.stop_worker(resident).await {
            self.log_line(&format!(
                "session worker {} stop after kill failed: {error:#}; the stop never durably started and stays retryable",
                resident.worker_id
            ));
            return;
        }
        // The archived-stop finalize (the plain kill's durable half): the killed tree's
        // scheduled jobs cancel durably and the root file carries the `archived` state, so
        // no wake pass can revive the session. A ledger-tombstoned delete also sweeps the
        // child's artifacts.
        let deleted_child = rest
            .get("rlmLedgerDelete")
            .and_then(Value::as_str)
            .and_then(crate::rlm_ledger::RlmLedgerDeleteReason::from_wire)
            .map(|_| crate::stop_cleanup::DeletedChild {
                child_id: crate::protocol::string_or_empty(rest.get("rlmChildId")),
            });
        self.finalize_worker_stop(resident, deleted_child.as_ref())
            .await;
    }

    /// The worker-driven idle passivation (TS's `idleEvictionMinutes`
    /// tier, whole-worker): an unowned worker whose park arm proved the
    /// idle state and crossed the threshold asks for its own graceful
    /// stop over the supervisor link — TS `canEvictWorker` reaches roots
    /// and children alike. The supervisor verifies the worker token,
    /// refuses a client-owned descriptor (TS `hasOwnerClient`), and re-reads
    /// the setting — the supervisor's own fresh-snapshot fence: a setting
    /// flipped to `"off"` (or past the threshold) between the worker's
    /// ask and the stop cancels the passivation. The stop runs under the
    /// eviction fence (TS `withEvictionFence`) and is the existing
    /// graceful path (`stop_worker`: durable tombstone, routed
    /// shutdown, process-retirement wait, registry removal, roster
    /// passivation), so the passivated worker's row stays visible and
    /// its next prompt (or an attach by durable id) wakes a fresh worker
    /// over the session file.
    pub(crate) async fn handle_worker_idle_passivation(
        self: &Arc<Self>,
        command_id: &str,
        type_name: &str,
        worker_token: &str,
        idle_minutes: Option<u64>,
    ) -> DaemonResponse {
        let Some(resident) = self.registry.find_by_token(worker_token).await else {
            return response_failure(
                Some(command_id),
                type_name,
                "Worker authentication failed",
                None,
            );
        };
        // The owner gate (TS `canEvictWorker`'s `hasOwnerClient` arm): a
        // client-owned worker never passivates itself.
        if resident.descriptor.lock().await.owner_client_id.is_some() {
            return response_failure(
                Some(command_id),
                type_name,
                "Idle passivation is refused for a client-owned worker",
                None,
            );
        }
        // The supervisor-side settings re-read (the fence): the same
        // `idleEvictionMinutes` surface the worker read.
        let cwd = std::env::current_dir().unwrap_or_else(|_| std::path::PathBuf::from("/"));
        let settings =
            bh_core::settings::SettingsManager::create(cwd.as_path(), &self.options.agent_dir);
        let threshold = match settings.get_idle_eviction() {
            bh_core::settings::IdleEviction::Off => {
                return response_success(Some(command_id), type_name, None);
            }
            bh_core::settings::IdleEviction::Minutes(minutes) => minutes,
        };
        // The idle claim the worker reported must match the live setting (a stale ask
        // against a raised threshold is refused).
        if let Some(reported) = idle_minutes {
            if reported != threshold {
                return response_success(Some(command_id), type_name, None);
            }
        }
        // TS `withEvictionFence`: holding every in-flight route permit
        // proves no routed request is still running on this worker (a
        // drained `cron_add` or prompt would fail TS's fresh
        // `canEvictWorker`), and refuses new client routes until the
        // stop has retired the worker. A request in flight defers the
        // passivation; the worker's next park re-asks.
        let Ok(fence) = Arc::clone(&resident.inflight).try_acquire_many_owned(
            u32::try_from(crate::backpressure::WORKER_INFLIGHT_CAPACITY)
                .expect("in-flight capacity fits u32"),
        ) else {
            return response_success(Some(command_id), type_name, None);
        };
        match self.stop_worker_releasing(&resident, Some(fence)).await {
            Ok(()) => {
                self.log_line(&format!(
                    "session worker {} passivated idle (idleEvictionMinutes={threshold})",
                    resident.worker_id
                ));
                response_success(Some(command_id), type_name, None)
            }
            Err(error) => response_failure(
                Some(command_id),
                type_name,
                &format!("Idle passivation stop failed: {error:#}"),
                None,
            ),
        }
    }

    pub(crate) async fn stop_worker(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
    ) -> anyhow::Result<()> {
        self.stop_worker_releasing(resident, None).await
    }

    /// The graceful stop; `fence` (the idle passivation's) is released
    /// past the retire. Every other stop caller passes `None`.
    async fn stop_worker_releasing(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        fence: Option<tokio::sync::OwnedSemaphorePermit>,
    ) -> anyhow::Result<()> {
        // The stop's durable intent persists BEFORE the worker is told (TS
        // `persistWorkerStopTombstone`): a supervisor that dies mid-stop, or a worker that
        // survives the escalation, must never be adopted as healthy by a later boot.
        self.persist_stop_tombstone_stop(resident).await?;
        // The stop is intentional and final: routes waiting out a replacement
        // must fail fast instead of parking on this worker.
        resident.transition(WorkerTransition::RetireStopped);
        // The fence releases past the retire (a tombstone-persist failure
        // fails the stop before it, and the worker stays fully
        // routable) and before the shutdown route, which needs a permit
        // of its own. A client route that acquires a freed permit next
        // sees the retire (the post-admission check in routing.rs).
        drop(fence);
        match self
            .route_command_typed(
                resident,
                "shutdown",
                json!({}),
                route_timeout_ms(),
                RouteAdmission::SupervisorInternal,
            )
            .await
        {
            Ok(response) if response.success => {}
            Ok(response) => {
                self.log_line(&format!(
                    "session worker {} shutdown route refused: {:?}",
                    resident.worker_id, response.error
                ));
            }
            Err(error) => {
                self.log_line(&format!(
                    "session worker {} shutdown route failed: {error:#}",
                    resident.worker_id
                ));
            }
        }
        // The per-session stop shares the terminal-stop contract: the descriptor dies only
        // with a provably-gone process — a worker that missed the shutdown stays adoptable.
        self.retire_worker_after_stop(resident, false).await;
        // A client-owned (ephemeral) worker's scheduled jobs die with the
        // registration (TS `cancelEphemeralWorkerScheduledJobs`).
        let ephemeral = resident.descriptor.lock().await.owner_client_id.is_some();
        if ephemeral {
            self.finalize_owned_stop(resident).await;
        }
        self.registry.remove(&resident.worker_id).await;
        self.registry.forget(&resident.worker_id).await;
        // The residency change lands in the scheduled-jobs invalidation (TS
        // `broadcastHeartbeatsChanged`): the stopped session's durable jobs are passive
        // from here on, so a snapshot from while it was live must not be served again.
        self.broadcast_heartbeats_changed();
        // TS `flipWorkerRosterEntriesInactive`: the stopped worker's rows settle in place —
        // owned non-ephemeral, non-queued rows passivate and keep their model/thinking/cwd;
        // tombstoned, queued, and ephemeral rows die with the stop.
        self.passivate_roster_worker(&resident.worker_id, ephemeral)
            .await;
        Ok(())
    }

    /// Delete one stopped worker's descriptor only after its process is provably gone (TS
    /// `stopWorkerUntracked`'s contract): deleting the descriptor of a live worker orphans
    /// it behind its lease. Returns whether the descriptor was deleted or already absent.
    pub(super) async fn retire_worker_after_stop(
        self: &Arc<Self>,
        resident: &Arc<ResidentWorker>,
        keep_interrupted_work: bool,
    ) -> bool {
        let (pid, start_id, recovery_journal_path, no_session) = {
            let descriptor = resident.descriptor.lock().await;
            (
                descriptor.pid as u32,
                descriptor.process_start_id.clone(),
                descriptor.recovery_journal_path.clone(),
                descriptor.create_command.no_session == Some(true),
            )
        };
        // An unobservable identity never receives the escalation's signals; a live process
        // behind such a pid keeps its tombstoned descriptor like a SIGKILL survivor (the
        // next boot retries the stop).
        let alive_unverified = (start_id.is_none()
            || crate::lease::get_process_start_id(pid).is_none())
            && crate::lease::is_process_alive(pid).unwrap_or(false);
        match crate::boot_reap::stop_process(pid, start_id.clone()).await {
            crate::boot_reap::ReapOutcome::Survived => {
                self.log_line(&format!(
                    "session worker {} survived the shutdown escalation; descriptor tombstoned for the next boot",
                    resident.worker_id
                ));
                false
            }
            _ if alive_unverified => {
                self.log_line(&format!(
                    "session worker {} cannot be identity-verified; descriptor tombstoned for the next boot",
                    resident.worker_id
                ));
                false
            }
            _ => {
                // The worker is provably gone, so its kernels can no longer
                // run their teardown reap: kill the `bash()` groups they
                // journaled before the descriptor dies with its files.
                self.reap_dead_worker_orphans(resident).await;
                if keep_interrupted_work
                    && !no_session
                    && crate::journal::WorkerRecoveryJournal::read_interrupted(Path::new(
                        &recovery_journal_path,
                    ))
                {
                    // A shutdown-continued worker keeps descriptor and journal so
                    // the next boot can adopt the interrupted work. An in-memory
                    // noSession worker has no saved conversation to adopt.
                    let mut descriptor = resident.descriptor.lock().await;
                    descriptor.stop_requested_at = None;
                    descriptor.archive_on_stop = None;
                    self.persist_descriptor_logged(resident, &descriptor);
                    return false;
                }
                // Metadata retirement historically treats failed liveness probes
                // as gone. Journal deletion needs positive owner-death evidence:
                // an unobservable process may still be writing durable work.
                if recovery_journal_owner_is_gone(
                    crate::lease::is_process_alive(pid).ok(),
                    start_id.as_deref(),
                    crate::lease::get_process_start_id(pid).as_deref(),
                ) {
                    let _ = std::fs::remove_file(&recovery_journal_path);
                }
                match std::fs::remove_file(&resident.descriptor_path) {
                    Err(error) if error.kind() != std::io::ErrorKind::NotFound => {
                        self.log_line(&format!(
                            "failed to retire the descriptor of session worker {}: {error}; descriptor kept",
                            resident.worker_id
                        ));
                        return false;
                    }
                    Ok(()) | Err(_) => {}
                }
                // The identity-pending side record dies with the descriptor it shadows
                // (an orphaned pending would shadow the next identity).
                let _ = crate::descriptor::clear_identity_pending(&resident.descriptor_path);
                // The reaper alone owns orphan-journal removal. A read or
                // identity-verified kill failure must preserve its retry records.
                true
            }
        }
    }

    /// Kill the `bash()` process groups a provably-dead worker's kernels
    /// journaled (TS `recoverUncertainWorkerOperations`' orphan sweep):
    /// a worker killed without its shutdown hook leaves them behind, and
    /// only the supervisor still knows the journal's path.
    pub(super) async fn reap_dead_worker_orphans(self: &Arc<Self>, resident: &Arc<ResidentWorker>) {
        // Capture one generation: a concurrent retry or registration may
        // replace the descriptor while the blocking identity probe runs.
        let (pid, start_id, orphan_path) = {
            let descriptor = resident.descriptor.lock().await;
            (
                descriptor.pid,
                descriptor.process_start_id.clone(),
                descriptor.orphan_process_journal_path.clone(),
            )
        };
        let Some(orphan_path) = orphan_path else {
            return;
        };
        let Ok(worker_pid) = i32::try_from(pid) else {
            return;
        };
        // The reap is blocking file I/O and kill signals (and on macOS a
        // `ps` probe): keep it off the async executor, as the adoption
        // identity probes do.
        let _ = tokio::task::spawn_blocking(move || {
            // Stop escalation and adopted-process watch failures do not
            // prove death. The proof and reap must use the same owner pid.
            if !recovery_journal_owner_is_gone(
                crate::lease::is_process_alive(worker_pid as u32).ok(),
                start_id.as_deref(),
                crate::lease::get_process_start_id(worker_pid as u32).as_deref(),
            ) {
                return;
            }
            bh_core::kernel::orphan_journal::reap_worker_orphan_processes(
                Path::new(&orphan_path),
                worker_pid,
            );
        })
        .await;
    }
}

/// A dead process or a verified replacement identity proves the old writer
/// is gone. Failed probes and missing live identities preserve the journal.
pub(super) fn recovery_journal_owner_is_gone(
    process_alive: Option<bool>,
    expected_start_id: Option<&str>,
    current_start_id: Option<&str>,
) -> bool {
    match process_alive {
        Some(false) => true,
        Some(true) => match (expected_start_id, current_start_id) {
            (Some(expected), Some(current)) => expected != current,
            _ => false,
        },
        None => false,
    }
}

/// Whether a worker process is provably gone (the journal-owner rule: dead, or its pid now
/// belongs to another process). Pid 0 records no identity and is never proof.
pub(super) async fn worker_process_gone(pid: u64, start_id: Option<String>) -> bool {
    let Ok(pid) = u32::try_from(pid) else {
        return false;
    };
    if pid == 0 {
        return false;
    }
    // On macOS the start-id probe shells out to `ps`: keep it off the executor.
    tokio::task::spawn_blocking(move || {
        recovery_journal_owner_is_gone(
            crate::lease::is_process_alive(pid).ok(),
            start_id.as_deref(),
            crate::lease::get_process_start_id(pid).as_deref(),
        )
    })
    .await
    .unwrap_or(false)
}

/// Probe a worker socket until it accepts connections or the connect budget runs out; the
/// error names the worker so a stuck launch reports which session never came up.
pub(super) async fn probe_worker_socket(
    worker_id: &str,
    socket_path: &Path,
    connect_deadline: tokio::time::Instant,
) -> Result<()> {
    // TS `WORKER_PROBE_BACKOFF_MIN_MS` doubles per retry up to `WORKER_PROBE_BACKOFF_MAX_MS`;
    // unix keeps the port's flat pause (see `launch_budget`).
    loop {
        if socket::can_connect(socket_path, Duration::from_millis(WORKER_CONNECT_PROBE_MS)).await {
            return Ok(());
        }
        if tokio::time::Instant::now() >= connect_deadline {
            return Err(anyhow!(
                "session worker {worker_id} did not come up in time"
            ));
        }
        tokio::time::sleep(Duration::from_millis(WORKER_CONNECT_BACKOFF_MS)).await;
    }
}

/// The shared worker-connect deadline: probes, connect, and auth must all fit inside one
/// worker-connect budget from spawn time (the TS default, or the env override). An override
/// past the representable range falls back to the default.
pub(super) fn worker_connect_deadline() -> tokio::time::Instant {
    let timeout_ms = std::env::var(WORKER_CONNECT_TIMEOUT_ENV)
        .ok()
        .and_then(|raw| raw.trim().parse::<u64>().ok())
        .filter(|ms| *ms > 0)
        .unwrap_or(DEFAULT_WORKER_CONNECT_TIMEOUT_MS);
    let now = tokio::time::Instant::now();
    now.checked_add(Duration::from_millis(timeout_ms))
        .unwrap_or_else(|| now + Duration::from_millis(DEFAULT_WORKER_CONNECT_TIMEOUT_MS))
}

impl Supervisor {
    /// The launch-probe deadline: the supervisor's pinned budget when
    /// one is set, else the process-wide env seam.
    pub(super) fn connect_deadline(&self) -> tokio::time::Instant {
        let budget = *self
            .worker_connect_budget
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        match budget {
            Some(budget) => tokio::time::Instant::now() + budget,
            None => worker_connect_deadline(),
        }
    }

    /// Test-only: pin this supervisor's launch-probe budget so a launch
    /// oracle fails its probe immediately without mutating the
    /// process-wide env var (a set value would leak into every parallel
    /// test's launch).
    #[cfg(test)]
    pub(crate) fn pin_worker_connect_budget_for_tests(&self, budget: Duration) {
        *self
            .worker_connect_budget
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner) = Some(budget);
    }
}

#[cfg(test)]
mod tests {
    use super::super::DaemonWorkerDescriptor;
    use super::*;

    fn supervisor_in(dir: &Path) -> Arc<Supervisor> {
        let agent_dir = dir.join("agent");
        std::fs::create_dir_all(&agent_dir).unwrap();
        Arc::new(
            Supervisor::new(crate::supervisor::SupervisorOptions {
                socket_path: dir.join("daemon.sock"),
                agent_dir,
            })
            .expect("supervisor"),
        )
    }

    fn reaped_pid() -> u32 {
        let mut child = std::process::Command::new("true")
            .spawn()
            .expect("spawn true");
        let pid = child.id();
        let _ = child.wait();
        pid
    }

    #[test]
    fn recovery_journal_retirement_requires_positive_owner_death_evidence() {
        for (alive, expected, current, gone) in [
            (Some(false), None, None, true),
            (Some(true), Some("old"), Some("new"), true),
            (Some(true), Some("same"), Some("same"), false),
            (Some(true), None, Some("current"), false),
            (Some(true), Some("expected"), None, false),
            (Some(true), None, None, false),
            (None, Some("old"), Some("new"), false),
            (None, None, None, false),
        ] {
            assert_eq!(
                recovery_journal_owner_is_gone(alive, expected, current),
                gone,
                "liveness={alive:?}, expected={expected:?}, current={current:?}"
            );
        }
    }

    #[tokio::test]
    async fn the_provably_gone_retire_removes_the_recovery_journal() {
        let dir = tempfile::tempdir().expect("temp dir");
        let supervisor = supervisor_in(dir.path());
        let descriptor_dir = supervisor.descriptor_dir.clone();
        let pid = reaped_pid();
        let journal_path = descriptor_dir.join("w-gone.recovery.jsonl");
        std::fs::write(&journal_path, "{}\n").expect("journal");
        let unowned_journal = descriptor_dir.join("w-unowned.recovery.jsonl");
        let unknown_journal = descriptor_dir.join("w-unknown.recovery.jsonl");
        let retained = b"{\"queued\":\"durable work\"}\n";
        std::fs::write(&unowned_journal, retained).expect("unowned journal");
        std::fs::write(&unknown_journal, retained).expect("unknown journal");
        std::fs::write(descriptor_dir.join("w-unknown.json"), "not json")
            .expect("unverifiable descriptor");
        // A failed journal read must survive descriptor retirement for retry.
        let orphan_path = descriptor_dir.join("w-gone.orphans.jsonl");
        let unreadable = [0xff, 0xfe];
        std::fs::write(&orphan_path, unreadable).expect("orphan journal");
        let descriptor: DaemonWorkerDescriptor = serde_json::from_value(json!({
            "orphanProcessJournalPath": orphan_path.to_string_lossy(),
            "version": 2,
            "workerId": "w-gone",
            "pid": pid,
            "socketPath": "/tmp/w-gone.sock",
            "recoveryJournalPath": journal_path.to_string_lossy(),
            "supervisorSocketPath": supervisor.options.socket_path.to_string_lossy(),
            "authenticationToken": "token",
            "rootActiveSessionId": "w-gone",
            "createdAt": "2026-10-07T00:00:00Z",
            "updatedAt": "2026-10-07T00:00:00Z",
            "lifecycle": "ready",
            "createCommand": {},
            "consecutiveFailures": 0,
        }))
        .expect("descriptor");
        let descriptor_path = descriptor_dir.join("w-gone.json");
        persist_worker(&descriptor_path, &descriptor).expect("descriptor persisted");
        let resident =
            ResidentWorker::new("w-gone".to_string(), descriptor, descriptor_path.clone());

        assert!(supervisor.retire_worker_after_stop(&resident, false).await);

        assert!(
            !journal_path.exists(),
            "the journal dies with the descriptor"
        );
        assert!(!descriptor_path.exists());
        assert_eq!(std::fs::read(orphan_path).unwrap(), unreadable);
        assert_eq!(std::fs::read(unowned_journal).unwrap(), retained);
        assert_eq!(std::fs::read(unknown_journal).unwrap(), retained);
    }
    #[tokio::test]
    async fn retirement_reports_unlink_failure_and_keeps_pending_identity_for_retry() {
        let dir = tempfile::tempdir().expect("temp dir");
        let supervisor = supervisor_in(dir.path());
        let descriptor_path = supervisor.descriptor_dir.join("w-retire.json");
        // No recorded identity means this fixture never reaches a signal
        // carrier. A directory forces an unlink error even when run as root.
        let descriptor: DaemonWorkerDescriptor = serde_json::from_value(json!({
            "version": 2,
            "workerId": "w-retire",
            "pid": 0,
            "socketPath": dir.path().join("worker.sock"),
            "recoveryJournalPath": dir.path().join("recovery.jsonl"),
            "supervisorSocketPath": supervisor.options.socket_path,
            "authenticationToken": "token",
            "rootActiveSessionId": "w-retire",
            "createdAt": "2026-10-07T00:00:00Z",
            "updatedAt": "2026-10-07T00:00:00Z",
            "lifecycle": "ready",
            "createCommand": {},
            "consecutiveFailures": 0,
        }))
        .expect("descriptor");
        std::fs::create_dir(&descriptor_path).expect("blocked descriptor path");
        crate::descriptor::write_identity_pending(
            &descriptor_path,
            "moved-session",
            "moved.jsonl",
            "2026-10-07T00:00:01Z",
        )
        .expect("pending identity");
        let resident =
            ResidentWorker::new("w-retire".to_string(), descriptor, descriptor_path.clone());

        assert!(!supervisor.retire_worker_after_stop(&resident, false).await);
        assert!(descriptor_path.is_dir());
        assert!(crate::descriptor::read_identity_pending(&descriptor_path).is_some());

        std::fs::remove_dir(&descriptor_path).expect("unblock descriptor path");
        persist_worker(&descriptor_path, &*resident.descriptor.lock().await)
            .expect("descriptor persisted for retry");
        assert!(supervisor.retire_worker_after_stop(&resident, false).await);
        assert!(!descriptor_path.exists());
        assert!(crate::descriptor::read_identity_pending(&descriptor_path).is_none());
        assert!(supervisor.retire_worker_after_stop(&resident, false).await);
    }

    #[tokio::test]
    async fn a_live_worker_keeps_its_orphan_journal() {
        let dir = tempfile::tempdir().expect("temp dir");
        let supervisor = supervisor_in(dir.path());
        let orphan_path = supervisor.descriptor_dir.join("w-live.orphans.jsonl");
        std::fs::write(&orphan_path, "").expect("orphan journal");
        let descriptor: DaemonWorkerDescriptor = serde_json::from_value(json!({
            "version": 2,
            "workerId": "w-live",
            "pid": std::process::id(),
            "socketPath": "/tmp/w-live.sock",
            "recoveryJournalPath": "/tmp/w-live.recovery.jsonl",
            "orphanProcessJournalPath": orphan_path.to_string_lossy(),
            "supervisorSocketPath": supervisor.options.socket_path.to_string_lossy(),
            "authenticationToken": "token",
            "rootActiveSessionId": "w-live",
            "createdAt": "2026-10-07T00:00:00Z",
            "updatedAt": "2026-10-07T00:00:00Z",
            "lifecycle": "ready",
            "createCommand": {},
            "consecutiveFailures": 0,
        }))
        .expect("descriptor");
        let resident = ResidentWorker::new(
            "w-live".to_string(),
            descriptor,
            supervisor.descriptor_dir.join("w-live.json"),
        );
        supervisor.reap_dead_worker_orphans(&resident).await;
        assert_eq!(std::fs::read(orphan_path).unwrap(), b"");
    }
}
