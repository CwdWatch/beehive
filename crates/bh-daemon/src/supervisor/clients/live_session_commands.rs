use super::{
    input_admission_id, response_failure, response_line, response_success, Arc, CommandCtx,
    DaemonCommand, Supervisor, TypedCreateRejection, Value,
};

impl Supervisor {
    /// Live-session create, message, prompt, and owned-session commands.
    pub(super) async fn execute_live_session_command(
        self: &Arc<Self>,
        ctx: CommandCtx<'_>,
    ) -> (Vec<Value>, bool) {
        match ctx.command {
            DaemonCommand::Create { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let client_id = effective_client_id.lock().unwrap().clone();
                match self.handle_create(command, client_id).await {
                    Ok(summary) => (
                        vec![response_line(&response_success(
                            Some(&command_id),
                            &type_name,
                            Some(summary),
                        ))],
                        false,
                    ),
                    Err(error) => {
                        // A typed worker rejection carries its wire info to the client.
                        let (message, error_info) =
                            match error.downcast_ref::<TypedCreateRejection>() {
                                Some(rejection) => (
                                    rejection.message.clone(),
                                    Some(rejection.error_info.clone()),
                                ),
                                None => (format!("{error:#}"), None),
                            };
                        (
                            vec![response_line(&response_failure(
                                Some(&command_id),
                                &type_name,
                                &message,
                                error_info,
                            ))],
                            false,
                        )
                    }
                }
            }
            DaemonCommand::SendMessage { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    ..
                } = ctx;
                let client_id = effective_client_id.lock().unwrap().clone();
                let response = self
                    .handle_send_message(&command_id, &client_id, command)
                    .await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::Prompt {
                active_session_id, ..
            }
            | DaemonCommand::PromptAndWait {
                active_session_id, ..
            } if input_admission_id(ctx.command).is_some_and(|id| !id.is_empty()) => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    connection,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // An admitted prompt: the cancellation checks, the admission-id rewrite,
                // and the owned commit around the routed prompt.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.route_prompt_with_admission(
                    connection,
                    command,
                    &client_id,
                    attached,
                    command_id,
                    type_name,
                    active_session_id,
                )
                .await
            }
            DaemonCommand::CancelPromptAdmission { .. } => {
                let CommandCtx {
                    command,
                    connection,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // The supervisor's status ladder over the admission registry.
                self.handle_cancel_prompt_admission(connection, command, &command_id, &type_name)
                    .await
            }
            DaemonCommand::CompleteOwnedSession { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_complete_owned_session(command, &client_id, &command_id, &type_name)
                    .await
            }
            DaemonCommand::PromoteOwnedSession { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_promote_owned_session(command, &client_id, &command_id, &type_name)
                    .await
            }
            DaemonCommand::RetryWorker { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // The recovery is a supervisor arm — the worker never sees the command.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_retry_worker(command, &client_id, &command_id, &type_name)
                    .await
            }
            DaemonCommand::AbortCompaction { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // The supervisor answers the abort itself: a wedged worker must not turn
                // the abort into its own 30s route timeout and a loader that never clears.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_abort_compaction(command, &client_id, attached, &command_id, &type_name)
                    .await
            }
            command => {
                self.execute_attach_command(CommandCtx { command, ..ctx })
                    .await
            }
        }
    }
}
