use super::*;

impl Supervisor {
    /// Session list, create, prompt, input-pause, and attach commands.
    pub(super) async fn execute_session_command(
        self: &Arc<Self>,
        ctx: CommandCtx<'_>,
    ) -> (Vec<Value>, bool) {
        match ctx.command {
            DaemonCommand::List {
                all,
                cwd,
                session_dir,
                ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let response = self
                    .handle_list(
                        command_id,
                        type_name,
                        *all,
                        cwd.clone(),
                        session_dir.clone(),
                    )
                    .await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::ListSavedSessions { .. } => {
                let CommandCtx {
                    command,
                    command_id,
                    stream,
                    ..
                } = ctx;
                let lines = self
                    .handle_saved_session_list(command, &command_id, stream)
                    .await;
                (lines, false)
            }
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
            DaemonCommand::SearchSessionContent {
                session_dir, query, ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let dir = match session_dir.as_deref() {
                    Some(dir) => crate::paths::expand_tilde(dir),
                    None => crate::paths::sessions_dir(&self.options.agent_dir),
                };
                let query = query.clone();
                let response = match dir {
                    Ok(dir) => match tokio::task::spawn_blocking(move || {
                        crate::session_content_search::search_session_content(&dir, &query)
                    })
                    .await
                    {
                        Ok(session_ids) => response_success(
                            Some(&command_id),
                            &type_name,
                            Some(json!({ "sessionIds": session_ids })),
                        ),
                        Err(error) => response_failure(
                            Some(&command_id),
                            &type_name,
                            &error.to_string(),
                            None,
                        ),
                    },
                    Err(error) => {
                        response_failure(Some(&command_id), &type_name, &error.to_string(), None)
                    }
                };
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
            DaemonCommand::RenameSavedSession { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // `rename_saved_session`: reservation ladder, then catalog rename or worker route.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_rename_saved_session(
                    command,
                    &client_id,
                    attached,
                    &command_id,
                    &type_name,
                )
                .await
            }
            DaemonCommand::DeleteSavedSession {
                active_session_id, ..
            } if active_session_id.is_none() => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Selector-less `delete_saved_session`: the supervisor's catalog delete.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_delete_saved_session(command, &client_id, &command_id, &type_name)
                    .await
            }
            command => {
                self.execute_schedule_command(CommandCtx { command, ..ctx })
                    .await
            }
        }
    }
}
