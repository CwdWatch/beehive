use super::{
    json, response_failure, response_line, response_success, Arc, CommandCtx, DaemonCommand,
    Supervisor, Value,
};

impl Supervisor {
    /// Session listing, content search, and saved-session rename/delete.
    pub(super) async fn execute_saved_session_command(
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
                self.execute_live_session_command(CommandCtx { command, ..ctx })
                    .await
            }
        }
    }
}
