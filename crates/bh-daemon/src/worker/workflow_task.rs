//! One named-workflow run: admission, the workflow itself, memory and context
//! rewrites, the result row, and the optional continuation turn.

use std::path::PathBuf;
use std::sync::Arc;

use bh_core::refinement::HarnessScope;
use serde_json::{json, Value};
use tokio::sync::Notify;

use super::{persist_custom_row, QueueCheckpoint, QueuedItem, SessionCore, WorkerRecoveryJournal};
use crate::rlm_children::SupervisorChildSessions;

/// The destination of a workflow's memory rewrite: output field, state dir, scope.
pub(super) type MemoryApply = (String, PathBuf, HarnessScope);

pub(super) struct WorkflowTask {
    pub(super) core: Arc<std::sync::Mutex<SessionCore>>,
    pub(super) events: Arc<super::connection::EventPump>,
    pub(super) engine: Arc<dyn crate::engine::SessionEngine>,
    pub(super) idle_notify: Arc<Notify>,
    pub(super) work_notify: Arc<Notify>,
    pub(super) workflow_runs: Arc<super::workflow_runs::WorkflowRunRegistry>,
    pub(super) recovery: Arc<std::sync::Mutex<Option<WorkerRecoveryJournal>>>,
    pub(super) host: Arc<SupervisorChildSessions>,
    pub(super) session: String,
    pub(super) run_id: String,
    pub(super) name: String,
    pub(super) input: Value,
    pub(super) queued_for_idle: bool,
    pub(super) applies_state: bool,
    pub(super) continue_turn: bool,
    pub(super) apply_context_field: Option<String>,
    pub(super) memory_apply: Option<MemoryApply>,
}

impl WorkflowTask {
    pub(super) async fn run(self) {
        if self.queued_for_idle && !self.await_idle_admission().await {
            return;
        }
        self.workflow_runs.mark_running(&self.run_id);
        let mut result = self.host.run_workflow(&self.name, self.input.clone()).await;
        let memory_backup = self.apply_memory_rewrite(&mut result);
        let (text, details, summary) = self.describe(&result, memory_backup);
        let row = json!({"role":"custom","customType":bh_types::slash_commands::SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE,
            "content":text,"display":true,"timestamp":crate::util::now_ms(),"details":details});
        let branch_entries = {
            let mut core = self.core.lock().unwrap();
            if core.generation != self.session {
                drop(core);
                self.workflow_runs.fail(
                    &self.run_id,
                    "target session changed while workflow was running",
                );
                return;
            }
            persist_custom_row(&mut core, &row);
            let branch_entries = summary.as_ref().and_then(|summary| {
                let store = core.store.as_mut()?;
                store
                    .persist_entry(
                        "compaction",
                        super::commands::workflow_context_compaction(summary, &self.name),
                    )
                    .ok()?;
                Some(store.branch_file_entries())
            });
            super::broadcast_custom_row_locked(&mut core, &self.events, &row);
            branch_entries
        };
        if let Some(branch_entries) = branch_entries {
            if let Err(error) = crate::branch_navigation::rebuild_engine_context(
                &self.engine,
                branch_entries,
                bh_core::session_engine::goal_driver::GoalBranchReload::SameTimeline,
            )
            .await
            {
                eprintln!("bh-daemon: workflow context rebuild failed: {error}");
            }
        }
        if self.applies_state {
            let mut core = self.core.lock().unwrap();
            if core.generation == self.session {
                core.compacting = false;
            }
            self.idle_notify.notify_waiters();
        }
        if self.continue_turn && result.is_ok() {
            self.queue_continuation();
        }
        self.workflow_runs.finish(&self.run_id, &result);
    }

    /// The result text and details row payload, plus the replacement context
    /// summary when the workflow produced one.
    fn describe(
        &self,
        result: &anyhow::Result<Value>,
        memory_backup: Option<PathBuf>,
    ) -> (String, Value, Option<String>) {
        let name = &self.name;
        let (mut text, mut details) = match result {
            Ok(output) => (
                format!("Workflow {name}\n{output:#}"),
                json!({"workflow":name,"severity":"info","output":output}),
            ),
            Err(error) => (
                format!("Workflow {name} failed: {error:#}"),
                json!({"workflow":name,"severity":"error","error":format!("{error:#}")}),
            ),
        };
        if let Some(backup) = memory_backup {
            details["memoryApplied"] = json!(true);
            details["memoryBackup"] = json!(backup);
        }
        let summary = result.as_ref().ok().and_then(|output| {
            self.apply_context_field
                .as_deref()
                .and_then(|field| output.get(field))
                .and_then(Value::as_str)
                .filter(|summary| !summary.trim().is_empty())
                .map(str::to_owned)
        });
        if self.apply_context_field.is_some() && summary.is_none() && result.is_ok() {
            text.push_str("\nContext rewrite failed: the configured output field was empty.");
            details["severity"] = json!("error");
            details["contextApplied"] = json!(false);
        }
        (text, details, summary)
    }

    /// Waits until the session is idle and takes the compaction gate. Returns
    /// false when the target session changed first (the run is failed).
    async fn await_idle_admission(&self) -> bool {
        loop {
            let idle = self.idle_notify.notified();
            tokio::pin!(idle);
            idle.as_mut().enable();
            let admitted = {
                let mut core = self.core.lock().unwrap();
                if core.generation != self.session || core.shutdown_requested {
                    self.workflow_runs.fail(
                        &self.run_id,
                        "target session changed before workflow admission",
                    );
                    return false;
                }
                if core.busy || core.compacting {
                    false
                } else {
                    core.compacting = true;
                    true
                }
            };
            if admitted {
                break;
            }
            idle.await;
        }
        true
    }

    /// Applies the workflow's memory output to the harness state; a failed
    /// apply turns the run into an error. Returns the backup path.
    fn apply_memory_rewrite(&self, result: &mut anyhow::Result<Value>) -> Option<PathBuf> {
        let mut memory_backup = None;
        if let (Ok(output), Some((field, dir, scope))) = (&*result, &self.memory_apply) {
            let applied = output
                .get(field)
                .ok_or_else(|| anyhow::anyhow!("workflow memory output field {field:?} is missing"))
                .and_then(|memories| {
                    bh_core::refinement::apply_workflow_memories(dir, *scope, memories)
                });
            match applied {
                Ok(backup) => memory_backup = backup,
                Err(error) => {
                    *result = Err(anyhow::anyhow!("apply workflow memory rewrite: {error:#}"));
                }
            }
        }
        memory_backup
    }

    /// Queues the "continue" input after a successful interrupting workflow.
    fn queue_continuation(&self) {
        let run_id = &self.run_id;
        let queued = {
            let mut core = self.core.lock().unwrap();
            if core.generation != self.session || core.shutdown_requested {
                false
            } else {
                let busy = core.busy;
                core.queued_input_suspended = false;
                let item = QueuedItem {
                    priority: super::QueuePriority::Human,
                    preview: None,
                    message: "Continue from the updated self.session state. Resume the interrupted task without repeating completed work.".to_string(),
                    custom_message: None,
                    agent_message: None,
                    queue_key: Some(format!("workflow-continuation:{run_id}")),
                    admission_id: None,
                    images: Vec::new(),
                    done: None,
                    queue_visible: busy,
                    policy: if busy { super::TurnPolicy::Queued } else { super::TurnPolicy::Direct },
                    forced_batch: false,
                };
                core.enqueue(
                    if busy {
                        super::Lane::FollowUp
                    } else {
                        super::Lane::Steering
                    },
                    item,
                );
                true
            }
        };
        if queued {
            super::checkpoint_queue_recovery(
                &self.recovery,
                &self.core,
                QueueCheckpoint::Admitted {
                    operation: "workflow_continuation",
                },
            );
            self.work_notify.notify_one();
        }
    }
}
