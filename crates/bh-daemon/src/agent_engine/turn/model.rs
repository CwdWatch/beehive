//! The model-turn runner: the streaming run over the built session agent,
//! the retry/failover policy application, and the quota-park mid-run arm.
use super::failover::FailoverState;
use super::{
    aborted_message, drop_trailing_assistant, retry_event_to_engine_event, AgentSessionEngine,
    EngineEvent, StopReason, TurnAdmission, TurnOnce, TurnPrompt, TurnResult,
};

impl AgentSessionEngine {
    /// Drive one admitted prompt through the retry-driver model loop and
    /// emit the turn outcome (provider-failure retries + final-row
    /// surfacing). The trailing `Done` is owned by the caller.
    pub(super) fn run_model_turn(
        &self,
        admission: TurnAdmission,
        prompt: &TurnPrompt,
        boundary_passed: &std::sync::Arc<std::sync::atomic::AtomicBool>,
        aborted: &dyn Fn() -> bool,
        emit: &mut dyn FnMut(EngineEvent) -> bool,
    ) -> TurnResult {
        let model = match self.resolve_model() {
            Ok(model) => model,
            Err(error) => {
                return TurnResult::Error {
                    error: error.to_string(),
                    assistant: None,
                };
            }
        };
        if let Some(error) = self.missing_credential_message(&model) {
            return TurnResult::Error {
                error,
                assistant: None,
            };
        }
        let agent = match self.session_agent(&model) {
            Ok(agent) => agent,
            Err(error) => {
                return TurnResult::Error {
                    error: format!("{error:#}"),
                    assistant: None,
                };
            }
        };
        // The delivery's cancel flag is consulted at the admission, before
        // the agent run registers: an abort landing in the [pickup,
        // registration] window is otherwise lost. Delivery-scoped by
        // construction.
        if aborted() {
            return TurnResult::Aborted;
        }
        // A routed image-model episode applies its override BEFORE the
        // first provider call: the serving target swaps to the image
        // model (the agent state itself never swaps — per-run, like TS).
        self.apply_armed_image_route(&agent);
        let policy = self.retry_policy();
        let failover_policy = self.failover_policy();
        // A routed episode serves (and fails over within) the ROUTED
        // model: the candidate chain derives from the serving model.
        let candidates = match self.armed_image_route() {
            Some(route) => self.failover_candidates(&route.target.model),
            None => self.failover_candidates(&model),
        };
        // The bh-core retry driver owns the attempt loop; this engine
        // owns one turn. The single `emit` reference is handed through
        // a RefCell slot to whichever closure is currently running.
        let emit_cell = std::cell::RefCell::new(emit);
        // The overflow compact-and-retry re-issues the loop without a new
        // user message, so its turn starts as a continuation (TS
        // `agent.continue()`); ordinary turns start fresh.
        let first_attempt = std::cell::Cell::new(matches!(admission, TurnAdmission::FreshPrompt));
        // Failover switch/restore re-bind the live agent's model, append
        // the model-change row, and re-bind the turn-boundary model facts
        // (`model.info` follows the session model). The first successful
        // backup response restores session state before tools, like TS; the
        // captured run still serves backup traffic until it settles.
        let core = {
            let guard = self.session.blocking_lock();
            guard.as_ref().cloned()
        };
        let failover = FailoverState::new(agent.clone(), core);
        // Retry/failover adoption telemetry (TS `auto_retry_start` counting):
        // retries increment `retry_count`, provider switches `failover_count`.
        // The semantic-edge recorder rides the same snapshot (TS
        // `prepareTurnRetry` / `clearTurnRetry` ride the retry events: the
        // parked id makes the retried call reuse the failed attempt's
        // idempotency key).
        let (telemetry, semantic_edges) = {
            let guard = self.session.blocking_lock();
            (
                guard.as_deref().and_then(|engine| engine.telemetry.clone()),
                guard
                    .as_deref()
                    .and_then(|engine| engine.session.semantic_edges()),
            )
        };
        // The quota-park seam (TS #2375): the retry chain consults the
        // engine at its give-up; a quota failure whose reset exceeds
        // the wait cap parks the session. The weak self keeps the
        // callback `'static`.
        let quota_parked_flag = std::sync::Arc::clone(&self.quota_parked_this_run);
        let engine_weak = self
            .self_weak
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone();
        // The auth-retry seam: refresh the rejected credential before the retry.
        let recovery_engine = engine_weak.clone();
        let auth_recovery: Option<bh_core::session_engine::auto_retry::AuthRecoveryCallback> =
            Some(&mut move |message| {
                let engine = recovery_engine.as_ref().and_then(std::sync::Weak::upgrade);
                let provider = message.provider.clone();
                Box::pin(async move {
                    use bh_core::session_engine::auto_retry::AuthRecovery;
                    let Some(engine) = engine else {
                        return AuthRecovery::Retry;
                    };
                    let refreshed = tokio::task::spawn_blocking(move || {
                        engine.refresh_rejected_request_auth(&provider)
                    })
                    .await;
                    match refreshed {
                        Ok(Err(failure)) => AuthRecovery::EndTurn(failure.to_string()),
                        Ok(Ok(())) | Err(_) => AuthRecovery::Retry,
                    }
                })
            });
        let park: Option<bh_core::session_engine::provider_park::ParkDecisionCallback> =
            Some(&mut move |message, abort| {
                let engine_weak = engine_weak.clone();
                let abort = abort.to_string();
                let quota_parked_flag = std::sync::Arc::clone(&quota_parked_flag);
                Box::pin(async move {
                    let engine = engine_weak.as_ref().and_then(std::sync::Weak::upgrade)?;
                    let outcome = engine.park_for_quota_reset(&message, &abort).await;
                    if outcome.is_some() {
                        quota_parked_flag.store(true, std::sync::atomic::Ordering::SeqCst);
                    }
                    outcome
                })
            });
        let overflow_window = match self.armed_image_route() {
            Some(route) => route.target.model.context_window,
            None => model.context_window,
        };
        // A final reply that cannot end the turn (cut off at the output
        // limit, or no visible text where an answer is owed) becomes a
        // retryable failure for the retry driver. Custom-row turns (harness
        // notices, agent messages) owe no answer: silence acknowledges them.
        let owes_answer = matches!(prompt, TurnPrompt::User { .. });
        let settle = move |assistant: bh_agent::types::AssistantMessage| {
            use bh_core::session_engine::provider_retry::{
                incomplete_reply_failure, incomplete_reply_reason,
            };
            match incomplete_reply_reason(&assistant, owes_answer, overflow_window) {
                Some(reason) => incomplete_reply_failure(assistant, reason),
                None => assistant,
            }
        };
        let attempt_env = AttemptEnv {
            agent: &agent,
            prompt,
            model: &model,
            boundary_passed,
            pending_model_changes: &failover.pending_model_changes,
            aborted,
            settle: &settle,
        };
        let restore_subscription = self.runtime.block_on(failover.subscribe_primary_restore());
        let (failover_ref, emit_ref) = (&failover, &emit_cell);
        let restore_primary = move || failover_ref.restore_primary(self, emit_ref);
        let result = self.runtime.block_on(
            bh_core::session_engine::provider_failover::run_turn_with_provider_failover(
                &policy,
                &failover_policy,
                &candidates,
                overflow_window,
                None,
                || {
                    let mut emit = emit_cell.borrow_mut();
                    let first = first_attempt.get();
                    first_attempt.set(false);
                    let env = &attempt_env;
                    async move { self.run_attempt(env, first, &mut **emit).await }
                },
                |event| {
                    let mut emit = emit_cell.borrow_mut();
                    let telemetry = telemetry.clone();
                    let semantic_edges = semantic_edges.clone();
                    async move {
                        note_retry_event(
                            telemetry.as_ref(),
                            semantic_edges.as_ref(),
                            event,
                            &mut **emit,
                        )
                    }
                },
                |delay| wait_for_retry(delay, aborted),
                |next: &bh_types::ai::Model| {
                    failover.capture_primary(self, &model);
                    let next = next.clone();
                    let failover = &failover;
                    let emit_cell = &emit_cell;
                    async move { failover.switch_to(self, next, emit_cell).await }
                },
                &restore_primary,
                park,
                auth_recovery,
            ),
        );
        self.runtime.block_on(restore_subscription.unsubscribe());
        // A failing awaited listener (including a failed model-change
        // append) exits the retry driver before its normal restore callback.
        // Always restore the transport as well, while preserving both errors.
        let result = match result {
            Err(error) => match self.runtime.block_on(restore_primary()) {
                Ok(_) => Err(error),
                Err(cleanup) => Err(anyhow::anyhow!(
                    "{error:#}; primary restoration also failed: {cleanup:#}"
                )),
            },
            Ok(message) => Ok(message),
        };
        // The parked delivery's acceptance: the driver never saw a settled
        // turn, so no reply, retry, or failover classification applies.
        if let Err(error) = &result {
            if error
                .downcast_ref::<super::QueuedDeliveryConsumed>()
                .is_some()
            {
                return TurnResult::Queued;
            }
        }
        turn_result_of(result)
    }

    /// The preflight validates the model SERVING the run: a model whose
    /// provider has no configured credential fails the run before the
    /// provider request, with the login-guidance message. A routed
    /// image-model episode authenticates its own image model.
    fn missing_credential_message(&self, model: &bh_types::ai::Model) -> Option<String> {
        let preflight_model = self
            .armed_image_route()
            .map_or_else(|| model.clone(), |route| route.target.model);
        if self.config.faux_script.is_none() && self.current_selection().api_key.is_none() {
            let auth = bh_core::auth::AuthStorage::create(&self.config.agent_dir);
            let registry = bh_core::models::ModelRegistry::create(
                auth,
                self.config.agent_dir.join("models.json"),
            );
            if !registry.has_configured_auth(&preflight_model) {
                let uses_oauth = registry
                    .auth
                    .get_all()
                    .credential(&preflight_model.provider)
                    .is_some_and(|credential| {
                        matches!(credential, bh_core::auth::AuthCredential::Oauth { .. })
                    });
                let message = if uses_oauth {
                    format!(
                        "Authentication failed for \"{}\". Credentials may have expired or network is unavailable.\n\nRun /login to update credentials.",
                        preflight_model.provider
                    )
                } else {
                    let docs = bh_core::packages::docs_path();
                    format!(
                        "No API key found for {}.\n\nUse /login to log into a provider via OAuth or API key. See:\n  {}\n  {}",
                        preflight_model.provider,
                        docs.join("providers.md").display(),
                        docs.join("models.md").display()
                    )
                };
                return Some(message);
            }
        }
        None
    }

    /// One provider attempt of the retry driver: run the turn once, and keep
    /// running while a threshold-yielded run asks for compaction between tool
    /// rounds.
    async fn run_attempt(
        &self,
        env: &AttemptEnv<'_>,
        first: bool,
        emit: &mut dyn FnMut(EngineEvent) -> bool,
    ) -> anyhow::Result<bh_agent::types::AssistantMessage> {
        let AttemptEnv {
            agent,
            prompt,
            model,
            boundary_passed,
            pending_model_changes,
            aborted,
            settle,
        } = env;
        // A retry re-issues the failed turn: the failed
        // assistant message leaves the loop context first
        // (TS `messages.slice(0, -1)`), then `continue`.
        if !first {
            drop_trailing_assistant(agent).await;
        }
        let mut admit_prompt = first;
        loop {
            let assistant = match self
                .run_turn_once(
                    agent,
                    prompt,
                    admit_prompt,
                    boundary_passed,
                    pending_model_changes,
                    aborted,
                    &mut *emit,
                )
                .await
            {
                Ok(TurnOnce::Message { assistant }) => *assistant,
                Ok(TurnOnce::None) => {
                    return Err(anyhow::anyhow!("No response produced."));
                }
                Ok(TurnOnce::Aborted) => return Ok(aborted_message(model)),
                // The parked delivery was consumed by the
                // running turn: no attempt reply exists, and
                // the retry driver must pass the acceptance
                // through (the sentinel reaches
                // `TurnResult::Queued` below).
                Ok(TurnOnce::Queued) => {
                    return Err(anyhow::Error::new(super::QueuedDeliveryConsumed));
                }
                Err(error) => return Err(error),
            };
            if !self
                .threshold_yielded
                .swap(false, std::sync::atomic::Ordering::SeqCst)
            {
                return Ok(settle(assistant));
            }
            // Requested boundaries stay owned by run_turns; consuming one here
            // would lose its explicit stop and goal-continuation semantics.
            let core = self.session.lock().await.clone();
            let pending = match core {
                Some(core) => {
                    core.turn_boundary.compaction_scheduled().await
                        || core.turn_boundary.refine_pending().await
                }
                None => false,
            };
            if aborted() {
                return Ok(aborted_message(model));
            }
            if pending
                || self
                    .config
                    .queued_steering_probe
                    .as_ref()
                    .is_some_and(|probe| probe())
            {
                return Ok(settle(assistant));
            }
            if aborted() {
                return Ok(aborted_message(model));
            }
            // Keep the retry/failover episode alive across this artificial
            // yield. The engine owns a multi-thread runtime; the synchronous
            // compaction boundary may re-enter it without holding async locks.
            let outcome = tokio::task::block_in_place(|| self.run_auto_compaction(&mut *emit));
            self.threshold_checks_enabled.store(
                outcome.continues_threshold_checks(),
                std::sync::atomic::Ordering::SeqCst,
            );
            if outcome == crate::auto_compaction::AutoCompactionRun::Cancelled || aborted() {
                return Ok(aborted_message(model));
            }
            if self
                .config
                .queued_steering_probe
                .as_ref()
                .is_some_and(|probe| probe())
            {
                return Ok(settle(assistant));
            }
            // Continue the tool run without dropping its successful assistant
            // or inserting another copy of the admitted user prompt.
            admit_prompt = false;
        }
    }
}

/// What one provider attempt reads from its turn.
struct AttemptEnv<'a> {
    agent: &'a std::sync::Arc<bh_agent::agent::Agent>,
    prompt: &'a TurnPrompt,
    model: &'a bh_types::ai::Model,
    boundary_passed: &'a std::sync::Arc<std::sync::atomic::AtomicBool>,
    pending_model_changes:
        &'a std::sync::Arc<std::sync::Mutex<Vec<bh_types::session::ModelChangeEntry>>>,
    aborted: &'a dyn Fn() -> bool,
    settle: &'a dyn Fn(bh_agent::types::AssistantMessage) -> bh_agent::types::AssistantMessage,
}

/// Classify the retry driver's outcome for the turn caller.
fn turn_result_of(result: anyhow::Result<bh_agent::types::AssistantMessage>) -> TurnResult {
    match result {
        Ok(message) => match message.stop_reason {
            // The failure already reached the transcript as the final
            // assistant message; the turn error still travels to
            // headless callers through the turn result.
            StopReason::Error => TurnResult::Error {
                error: message
                    .error_message
                    .clone()
                    .filter(|error| !error.is_empty())
                    .unwrap_or_else(|| "Assistant response failed".to_string()),
                assistant: Some(Box::new(message)),
            },
            StopReason::Aborted => TurnResult::Aborted,
            _ => TurnResult::Message(Box::new(message)),
        },
        Err(error) => TurnResult::Error {
            error: error.to_string(),
            assistant: None,
        },
    }
}

/// Record one retry event for telemetry and the semantic-edge recorder, then
/// forward it to the client.
///
/// TS parks the id at `auto_retry_start` and clears it at the settle
/// (`_resolveRetry`), so a body-identical retry reuses the failed attempt's
/// id; the parked id lives until the next turn mints over it otherwise.
fn note_retry_event(
    telemetry: Option<&std::sync::Arc<bh_core::session_engine::telemetry::SessionTelemetry>>,
    semantic_edges: Option<
        &std::sync::Arc<bh_core::session_engine::semantic_edges::SemanticEdgeRecorder>,
    >,
    event: bh_core::session_engine::auto_retry::AutoRetryEvent,
    emit: &mut dyn FnMut(EngineEvent) -> bool,
) -> anyhow::Result<()> {
    if let Some(recorder) = semantic_edges {
        match &event {
            bh_core::session_engine::auto_retry::AutoRetryEvent::Start { .. } => {
                recorder.prepare_turn_retry();
            }
            bh_core::session_engine::auto_retry::AutoRetryEvent::End { .. } => {
                recorder.clear_turn_retry();
            }
        }
    }
    if let Some(telemetry) = telemetry {
        telemetry.note_auto_retry_event(&event);
    }
    if !emit(retry_event_to_engine_event(event)) {
        anyhow::bail!("emit cancelled");
    }
    Ok(())
}

/// Abort-aware retry wait: the cancel flag stops the sleep early (TS
/// `_retryAbortController`). `true` when the delay elapsed.
async fn wait_for_retry(delay: std::time::Duration, aborted: &dyn Fn() -> bool) -> bool {
    let deadline = tokio::time::Instant::now() + delay;
    loop {
        if aborted() {
            return false;
        }
        if tokio::time::Instant::now() >= deadline {
            return true;
        }
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    }
}
