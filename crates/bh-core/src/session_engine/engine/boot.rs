//! Pieces of `create_session` that stand alone: the rows a kernel boot parks
//! before the session exists, the session-start entries, and the image-route
//! reset listener.

use std::sync::{Arc, Mutex, Weak};

use bh_agent::agent::Agent;
use bh_agent::agent_loop::ShouldStopAfterTurnFn;
use bh_agent::types::{AgentEvent, ThinkingLevel};
use bh_types::session::CustomMessage;

use crate::kernel::provisioner::{
    IpythonKernelProvisioner as KernelProvisioner, RestoreCallback, UnavailableSkillsCallback,
};
use crate::session::billed_row::BilledRow;
use crate::session::manager::SessionManager;
use crate::session_engine::goal_driver::GoalDriver;
use crate::session_engine::image_model_routing::ImageModelRouter;
use crate::session_engine::rlm_usage::RlmChildUsageStore;
use crate::session_engine::telemetry::SessionTelemetry;
use crate::session_engine::turn_boundary::ModelInfo;
use crate::session_engine::{skills_unavailable_notice, state_restore_notice};

/// The mailbox of notice rows a boot settled before the `AgentSession`
/// existed; the session adopts it once constructed.
pub(super) type BootNoticeRows = Arc<Mutex<Vec<CustomMessage>>>;

pub(super) fn push_boot_notice(rows: &BootNoticeRows, row: CustomMessage) {
    rows.lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner)
        .push(row);
}

/// Only a genuine revive fires the notice (the provisioner suppresses the
/// callback when no snapshot existed).
pub(super) fn restore_notice_callback(rows: &BootNoticeRows) -> RestoreCallback {
    let rows = Arc::clone(rows);
    Arc::new(move |result| push_boot_notice(&rows, state_restore_notice::notice_message(result)))
}

/// The broken skills and their import errors ride the next admitted turn, so
/// the model learns before its first call.
pub(super) fn unavailable_skills_notice_callback(
    rows: &BootNoticeRows,
) -> UnavailableSkillsCallback {
    let rows = Arc::clone(rows);
    Arc::new(move |errors| {
        push_boot_notice(&rows, skills_unavailable_notice::notice_message(errors));
    })
}

/// What the session log already holds, deciding which start entries are due.
#[derive(Clone, Copy)]
pub(super) struct SessionStart {
    pub resumed: bool,
    pub has_thinking_entry: bool,
    pub has_service_tier_entry: bool,
}

/// Append the model, thinking-level, and service-tier entries a fresh
/// session starts with, and the ones a resumed session lacks.
pub(super) fn record_session_start_entries(
    session: &mut SessionManager,
    start: SessionStart,
    model: &bh_agent::types::Model,
    thinking_level: ThinkingLevel,
    service_tier: bh_types::ai::ServiceTier,
) -> std::io::Result<()> {
    let thinking = format!("{thinking_level:?}").to_lowercase();
    if !start.resumed {
        session.append_model_change(&model.provider, &model.id)?;
        session.append_thinking_level_change(&thinking)?;
    } else if !start.has_thinking_entry {
        session.append_thinking_level_change(&thinking)?;
    }
    if !start.resumed || !start.has_service_tier_entry {
        session.append_service_tier_change(Some(service_tier))?;
    }
    Ok(())
}

/// Reset the image route and the model override when a run ends, so a
/// leftover override never leaks into a later `continue_run`. The listener
/// lives ON the agent, so it holds only a weak reference to it.
pub(super) async fn reset_image_route_at_agent_end(agent: &Arc<Agent>, router: ImageModelRouter) {
    let agent_at_end: Weak<Agent> = Arc::downgrade(agent);
    agent
        .subscribe(move |event, _signal| {
            let router = router.clone();
            let agent_at_end = agent_at_end.clone();
            Box::pin(async move {
                if matches!(event, AgentEvent::AgentEnd { .. }) {
                    (router.swap_target)(None);
                    if let Some(agent) = agent_at_end.upgrade() {
                        agent.set_model_override(None);
                    }
                }
                Ok(())
            })
        })
        .await;
}

/// The background MCP settle's per-server open bound (the kernel's
/// `mcp_status` listing opens each not-yet-connected server bounded per
/// server; the settle is off every user-visible path, so the bound only
/// keeps the background task from outliving a wedged server forever).
const MCP_SETTLE_PER_SERVER_TIMEOUT_MS: u64 = 10_000;

/// Open the configured generic MCP servers in the background once the
/// kernel is up.
///
/// The MCP settle rides the same background posture (the
/// parallel-startup rule: nothing user-visible waits on the MCP
/// spawn/settle; the join point is first use): once the kernel is
/// up, the configured generic servers open in the background via
/// the bounded `mcp_status` listing the connections view uses, so
/// tool discovery is warm by the first turn. A tool call or
/// listing that arrives first is never raced to an error — the
/// runtime's registry serializes per-server opens on its lock and
/// then reuses the open connection, so the earliest user of a
/// server joins the settle's in-flight open and succeeds.
pub(super) fn spawn_mcp_settle(provisioner: &Arc<KernelProvisioner>, servers: Vec<String>) {
    let provisioner = Arc::clone(provisioner);
    tokio::spawn(async move {
        if provisioner.ensure(None, None).await.is_ok() {
            if let Some(manager) = provisioner.manager() {
                let _ = manager
                    .mcp_tool_listing(&servers, MCP_SETTLE_PER_SERVER_TIMEOUT_MS)
                    .await;
            }
        }
    });
}

/// Each row the session's durable store appends that bills a model call
/// outside the agent loop charges the running goal and the telemetry run.
pub(super) async fn charge_billed_rows_to(
    store: &Arc<dyn RlmChildUsageStore>,
    goal_driver: &tokio::sync::Mutex<GoalDriver>,
    telemetry: Option<Arc<SessionTelemetry>>,
) {
    let charge_goal = goal_driver.lock().await.billed_row_recorder();
    store
        .observe_billed_rows(Arc::new(move |row: &BilledRow| {
            charge_goal(&row.usage);
            if let Some(telemetry) = &telemetry {
                telemetry.note_billed_call(&row.usage);
            }
        }))
        .await;
}

/// The after-turn stop hook: a queued steering message stops the run, else
/// the host's boundary hook decides.
pub(super) fn stop_after_turn_hook(
    steering: Option<Arc<dyn Fn() -> bool + Send + Sync>>,
    boundary: Option<ShouldStopAfterTurnFn>,
) -> ShouldStopAfterTurnFn {
    Arc::new(move |context| {
        let steering = steering.clone();
        let boundary = boundary.clone();
        Box::pin(async move {
            if steering.as_ref().is_some_and(|probe| probe()) {
                return Ok(true);
            }
            match boundary {
                Some(hook) => hook(context).await,
                None => Ok(false),
            }
        })
    })
}

/// The `model.info` facts, captured before the model moves into the loop.
pub(super) fn resolve_model_info(
    full: Option<bh_types::ai::Model>,
    model: &bh_agent::types::Model,
) -> ModelInfo {
    match full {
        Some(full) => ModelInfo {
            id: full.id,
            provider: full.provider,
            input: full.input,
        },
        None => ModelInfo {
            id: model.id.clone(),
            provider: model.provider.clone(),
            input: Vec::new(),
        },
    }
}
