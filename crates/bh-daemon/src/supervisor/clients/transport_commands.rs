use super::{
    json, response_line, response_success, Arc, CommandCtx, DaemonCommand, Supervisor, Value,
};

impl Supervisor {
    /// Worker transport lookups, provider status, and persistent shells.
    pub(super) async fn execute_transport_command(
        self: &Arc<Self>,
        ctx: CommandCtx<'_>,
    ) -> (Vec<Value>, bool) {
        match ctx.command {
            DaemonCommand::GetDirectWorkerTransport {
                active_session_id, ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Direct-attach ticket: a single-use grant for a registered session, handed to
                // the client with the worker's own socket; it stays out of the streaming path.
                let response = self
                    .handle_get_direct_worker_transport(&command_id, &type_name, active_session_id)
                    .await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::GetWorkerPeerTransport {
                worker_token,
                target_active_session_id,
                ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Worker-to-worker peer ticket: a single-use `worker` grant pushed into
                // the target worker's memory, so the delivery bypasses this route plane.
                let response = self
                    .handle_get_worker_peer_transport(
                        &command_id,
                        &type_name,
                        worker_token,
                        target_active_session_id,
                    )
                    .await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::ListPersistentShells { .. } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // The machine-wide persistent shells, each with its assigned session id.
                let agent_dir = self.options.agent_dir.clone();
                let line = crate::persistent_shells::respond(&command_id, &type_name, move || {
                    Ok(Some(
                        json!({ "activities": crate::persistent_shells::shell_rows(&agent_dir) }),
                    ))
                })
                .await;
                (vec![line], false)
            }
            DaemonCommand::GetProviderStatus { refresh, .. } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let policy = if *refresh {
                    bh_core::provider_status::CachePolicy::Refetch
                } else {
                    bh_core::provider_status::CachePolicy::UseCache
                };
                let providers =
                    bh_core::provider_status::provider_statuses(&self.options.agent_dir, policy)
                        .await;
                self.note_provider_status_viewed(&providers, policy);
                let response = response_success(
                    Some(&command_id),
                    &type_name,
                    Some(json!({ "providers": providers })),
                );
                (vec![response_line(&response)], false)
            }
            DaemonCommand::TailPersistentShell {
                shell_id, lines, ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let agent_dir = self.options.agent_dir.clone();
                let (shell_id, lines) = (shell_id.clone(), *lines as usize);
                let line = crate::persistent_shells::respond(&command_id, &type_name, move || {
                    crate::persistent_shells::output_tail(&agent_dir, &shell_id, lines)
                        .map(|tail| tail.map(|tail| json!({ "shellId": shell_id, "tail": tail })))
                })
                .await;
                (vec![line], false)
            }
            DaemonCommand::KillPersistentShell { shell_id, .. } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let agent_dir = self.options.agent_dir.clone();
                let shell_id = shell_id.clone();
                let line = crate::persistent_shells::respond(&command_id, &type_name, move || {
                    crate::persistent_shells::kill_shell(&agent_dir, &shell_id)
                        .map(|known| known.then(|| json!({ "shellId": shell_id })))
                })
                .await;
                (vec![line], false)
            }
            command => {
                self.execute_saved_session_command(CommandCtx { command, ..ctx })
                    .await
            }
        }
    }
}
