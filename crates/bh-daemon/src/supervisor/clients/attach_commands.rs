use super::{response_line, response_success, Arc, CommandCtx, DaemonCommand, Supervisor, Value};

impl Supervisor {
    /// Input-pause leases and client attach/detach.
    pub(super) async fn execute_attach_command(
        self: &Arc<Self>,
        ctx: CommandCtx<'_>,
    ) -> (Vec<Value>, bool) {
        match ctx.command {
            DaemonCommand::AcquireSessionInputPause { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    connection,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // The supervisor-owned lease path: resolve, rewrite the lease key, forward, record.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_acquire_session_input_pause(
                    connection,
                    command,
                    &client_id,
                    &command_id,
                    &type_name,
                )
                .await
            }
            DaemonCommand::ReleaseSessionInputPause { .. } => {
                let CommandCtx {
                    command,
                    connection,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                self.handle_release_session_input_pause(
                    connection,
                    command,
                    &command_id,
                    &type_name,
                )
                .await
            }
            DaemonCommand::Detach {
                active_session_id, ..
            } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    connection,
                    command_id,
                    type_name,
                    stream,
                    ..
                } = ctx;
                // Detach carries the pause-lease bookkeeping: mark the detaching sessions and
                // bump the epoch BEFORE the routed detach, then release the client's leases.
                let client_id = effective_client_id.lock().unwrap().clone();
                let attached_ids = attached.session_ids();
                let marked = Self::begin_detach_pause_bookkeeping(
                    connection,
                    active_session_id.as_deref(),
                    &attached_ids,
                );
                let outcome = self
                    .route_client_command(
                        command,
                        &client_id,
                        attached,
                        command_id.clone(),
                        type_name.clone(),
                        Some(stream),
                    )
                    .await;
                // A selector that resolves to nothing detaches nothing and still answers success.
                if outcome.0.first().is_some_and(|line| {
                    line.get("success").and_then(Value::as_bool) == Some(false)
                        && line
                            .get("error")
                            .and_then(Value::as_str)
                            .is_some_and(crate::protocol::is_unknown_active_session)
                }) {
                    return (
                        vec![response_line(&response_success(
                            Some(&command_id),
                            &type_name,
                            None,
                        ))],
                        false,
                    );
                }
                let succeeded = outcome
                    .0
                    .first()
                    .is_some_and(|line| line.get("success").and_then(Value::as_bool) == Some(true));
                if succeeded {
                    self.release_client_pauses_for_sessions(connection, &marked)
                        .await;
                }
                outcome
            }
            DaemonCommand::Reattach {
                active_session_id,
                target_active_session_id,
                ..
            } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    connection,
                    command_id,
                    type_name,
                    stream,
                    ..
                } = ctx;
                // Reattach clears the detach marks for the reattached sessions (TS
                // reattach arm): a reattached session may acquire pauses again.
                let client_id = effective_client_id.lock().unwrap().clone();
                let outcome = self
                    .route_client_command(
                        command,
                        &client_id,
                        attached,
                        command_id,
                        type_name,
                        Some(stream),
                    )
                    .await;
                let mut cleared = vec![active_session_id.clone(), target_active_session_id.clone()];
                if let Ok(resident) = self.registry.resolve(target_active_session_id).await {
                    cleared.push(resident.worker_id.clone());
                }
                Self::clear_detaching_after_reattach(connection, &cleared);
                outcome
            }
            command => {
                self.execute_schedule_command(CommandCtx { command, ..ctx })
                    .await
            }
        }
    }
}
