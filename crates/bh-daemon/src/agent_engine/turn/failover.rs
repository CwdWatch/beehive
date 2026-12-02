//! The provider-failover state of one model turn: the captured primary
//! target, the model-change rows owed to the transcript, and the switch /
//! restore steps the retry driver calls.
use super::{
    json_round_trip, map_thinking_level, AgentSessionEngine, EngineEvent, ProviderTarget,
    StopReason,
};

use std::sync::{Arc, Mutex};

/// The turn's single `emit` reference, handed to whichever failover step is running.
pub(super) type EmitCell<'a> = std::cell::RefCell<&'a mut (dyn FnMut(EngineEvent) -> bool + 'a)>;

#[derive(Clone)]
struct FailoverPrimary {
    model: bh_types::ai::Model,
    thinking_level: bh_agent::types::ThinkingLevel,
    session_restored: bool,
}

pub(super) struct FailoverState {
    /// The failover-captured primary target state (TS `_backupModel`): session
    /// state restores at successful `message_end`; request auth stays on the
    /// backup until the active run settles.
    primary: Arc<Mutex<Option<FailoverPrimary>>>,
    pub(super) pending_model_changes: Arc<Mutex<Vec<bh_types::session::ModelChangeEntry>>>,
    agent: Arc<bh_agent::agent::Agent>,
    core: Option<Arc<super::super::CoreSessionEngine>>,
    persistence: Option<Arc<tokio::sync::Mutex<bh_core::session::manager::SessionManager>>>,
}

impl FailoverState {
    pub(super) fn new(
        agent: Arc<bh_agent::agent::Agent>,
        core: Option<Arc<super::super::CoreSessionEngine>>,
    ) -> Self {
        let persistence = core.as_ref().map(|core| core.session.shared_persistence());
        Self {
            primary: Arc::new(Mutex::new(None)),
            pending_model_changes: Arc::new(Mutex::new(Vec::new())),
            agent,
            core,
            persistence,
        }
    }

    /// Restore session state at the first successful backup response, awaited
    /// before tool execution. The agent loop has already captured its serving
    /// model, so restoring session state here does not redirect the remaining
    /// backup provider requests.
    pub(super) async fn subscribe_primary_restore(&self) -> bh_agent::agent::Subscription {
        // Awaited before tool execution. The agent loop has already
        // captured its serving model, so restoring session state here
        // does not redirect the remaining backup provider requests.
        let primary_state = self.primary.clone();
        let pending_model_changes = self.pending_model_changes.clone();
        let agent_weak = std::sync::Arc::downgrade(&self.agent);
        let core = self.core.clone();
        let persistence = self.persistence.clone();
        self.agent
            .subscribe(move |event, _signal| {
                let primary_state = primary_state.clone();
                let pending_model_changes = pending_model_changes.clone();
                let agent_weak = agent_weak.clone();
                let core = core.clone();
                let persistence = persistence.clone();
                Box::pin(async move {
                    let bh_agent::types::AgentEvent::MessageEnd {
                        message:
                            bh_agent::types::AgentMessage::Standard(
                                bh_agent::types::Message::Assistant(assistant),
                            ),
                    } = event
                    else {
                        return Ok(());
                    };
                    if matches!(
                        assistant.stop_reason,
                        StopReason::Error | StopReason::Aborted
                    ) {
                        return Ok(());
                    }
                    let primary = primary_state
                        .lock()
                        .unwrap_or_else(std::sync::PoisonError::into_inner)
                        .clone();
                    let Some(primary) = primary.filter(|primary| !primary.session_restored) else {
                        return Ok(());
                    };
                    let Some(agent) = agent_weak.upgrade() else {
                        return Ok(());
                    };
                    let model = json_round_trip(&primary.model)
                        .ok_or_else(|| anyhow::anyhow!("model conversion failed"))?;
                    agent
                        .set_model_and_thinking_level(model, primary.thinking_level)
                        .await;
                    if let Some(core) = core {
                        core.update_model_facts(&primary.model);
                    }
                    if let Some(persistence) = persistence {
                        persistence
                            .lock()
                            .await
                            .append_model_change(&primary.model.provider, &primary.model.id)?;
                    }
                    // The later run_once subscriber forwards this after the
                    // assistant row and before tool execution, matching TS.
                    pending_model_changes
                        .lock()
                        .unwrap_or_else(std::sync::PoisonError::into_inner)
                        .push(bh_types::session::ModelChangeEntry {
                            provider: primary.model.provider.clone(),
                            model_id: primary.model.id.clone(),
                        });
                    if let Some(primary) = primary_state
                        .lock()
                        .unwrap_or_else(std::sync::PoisonError::into_inner)
                        .as_mut()
                    {
                        primary.session_restored = true;
                    }
                    Ok(())
                })
            })
            .await
    }

    /// Capture the primary state once (TS `_backupModel`), restored when the
    /// successful backup response arrives.
    pub(super) fn capture_primary(&self, engine: &AgentSessionEngine, model: &bh_types::ai::Model) {
        let mut primary = self
            .primary
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        if primary.is_none() {
            *primary = Some(FailoverPrimary {
                model: model.clone(),
                thinking_level: map_thinking_level(engine.effective_thinking()),
                session_restored: false,
            });
        } else if let Some(primary) = primary.as_mut() {
            primary.session_restored = false;
        }
    }

    /// Re-bind the live agent and the serving target to the failover model.
    pub(super) async fn switch_to(
        &self,
        engine: &AgentSessionEngine,
        next: bh_types::ai::Model,
        emit_cell: &EmitCell<'_>,
    ) -> anyhow::Result<()> {
        let agent_model =
            json_round_trip(&next).ok_or_else(|| anyhow::anyhow!("model conversion failed"))?;
        // Clamp the level to the switched-to model (TS
        // `clampThinkingLevel`); the primary restores with
        // the primary.
        let clamped = bh_ai::models::clamp_thinking_level(&next, engine.effective_thinking());
        // The stream's provider target follows the switch (the same slot
        // `set_model` swaps).
        {
            // The switch's install serializes with the
            // other slot writers (the restore path in
            // the sibling callback takes the same lock):
            // the turn runs on the blocking pool, so the
            // write never touches an async executor
            // worker.
            let _reload_serialized = engine
                .reload_lock
                .lock()
                .unwrap_or_else(std::sync::PoisonError::into_inner);
            // A routed episode keeps serving the route's
            // target across the failover switch — through
            // the fenced install (the route lock covers
            // the clone and the slot write together).
            if !engine.install_armed_route_target() {
                let mut target = engine
                    .provider_target
                    .write()
                    .expect("provider target lock");
                // The daemon's stream re-resolves
                // request auth per provider call: the
                // slot's auth half is write-only here.
                *target = Some(ProviderTarget {
                    service_tier: *engine.service_tier.read().expect("service tier lock"),
                    api_key: None,
                    model: next.clone(),
                    headers: None,
                });
            }
        }
        self.agent.set_model(agent_model).await;
        self.agent
            .set_thinking_level(map_thinking_level(clamped))
            .await;
        if let Some(core) = &self.core {
            core.update_model_facts(&next);
        }
        if let Some(persistence) = &self.persistence {
            let mut session = persistence.lock().await;
            session.append_model_change(&next.provider, &next.id)?;
        }
        if !(emit_cell.borrow_mut())(EngineEvent::ModelChange(
            bh_types::session::ModelChangeEntry {
                provider: next.provider.clone(),
                model_id: next.id.clone(),
            },
        )) {
            anyhow::bail!("Model switch persistence was cancelled");
        }
        Ok(())
    }

    /// Put the captured primary model back; the label of the restored model.
    pub(super) fn restore_primary<'a, 'e: 'a>(
        &'a self,
        engine: &'a AgentSessionEngine,
        emit_cell: &'a EmitCell<'e>,
    ) -> impl std::future::Future<Output = anyhow::Result<Option<String>>> + 'a + use<'a, 'e> {
        let primary = self
            .primary
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone();
        async move {
            let Some(FailoverPrimary {
                model: primary_model,
                thinking_level,
                session_restored,
            }) = primary
            else {
                return Ok(None);
            };
            let agent_model = json_round_trip(&primary_model)
                .ok_or_else(|| anyhow::anyhow!("model conversion failed"))?;
            {
                // The restore serializes with the other
                // slot writers (`set_model`, the failover
                // switch, the image-route apply/clear): the
                // lock makes the last writer leave the newest
                // target standing. The whole turn (this
                // closure included) runs on the blocking
                // pool — the worker parks the turn there
                // (`worker/turn.rs`) — so the slot write
                // below never touches an async executor
                // worker; only a concurrently reloading
                // session waits on this span.
                let _reload_serialized = engine
                    .reload_lock
                    .lock()
                    .unwrap_or_else(std::sync::PoisonError::into_inner);
                // The armed-route install goes through the
                // fenced helper (no provider-slot lock held
                // across the route read).
                if !engine.install_armed_route_target() {
                    // The restored target carries the model and
                    // the tier: the daemon's stream re-resolves
                    // request auth per provider call, so the
                    // slot's auth half is write-only here.
                    let target = engine.restored_primary_target(&primary_model);
                    *engine
                        .provider_target
                        .write()
                        .expect("provider target lock") = Some(target);
                }
            }
            self.agent.set_model(agent_model).await;
            self.agent.set_thinking_level(thinking_level).await;
            if let Some(core) = &self.core {
                core.update_model_facts(&primary_model);
            }
            if let Some(persistence) = self.persistence.as_ref().filter(|_| !session_restored) {
                persistence
                    .lock()
                    .await
                    .append_model_change(&primary_model.provider, &primary_model.id)?;
            }
            if !session_restored
                && !(emit_cell.borrow_mut())(EngineEvent::ModelChange(
                    bh_types::session::ModelChangeEntry {
                        provider: primary_model.provider.clone(),
                        model_id: primary_model.id.clone(),
                    },
                ))
            {
                anyhow::bail!("Model restoration persistence was cancelled");
            }
            if let Some(primary) = self
                .primary
                .lock()
                .unwrap_or_else(std::sync::PoisonError::into_inner)
                .as_mut()
            {
                primary.session_restored = true;
            }
            Ok(Some(format!(
                "{}/{}",
                primary_model.provider, primary_model.id
            )))
        }
    }
}
