use super::{
    daemon_closing_shutdown_event, response_line, response_success, Arc, ClientRouting, CommandCtx,
    DaemonCommand, Ordering, Supervisor, Value,
};

impl Supervisor {
    /// Daemon lifecycle and worker-facing commands: shutdown, roster, worker registration.
    pub(super) async fn execute_daemon_command(
        self: &Arc<Self>,
        ctx: CommandCtx<'_>,
    ) -> (Vec<Value>, bool) {
        match ctx.command {
            DaemonCommand::AckResult { .. } => (Vec::new(), false),
            DaemonCommand::Restart { .. } | DaemonCommand::Shutdown { .. } => {
                let CommandCtx {
                    request_client_id,
                    connection_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // WHO asked: the request's client id and command id land in the daemon log
                // the moment the drain commits, so the client that stopped the daemon is
                // nameable from the log alone. Both values are newline-stripped: a
                // client-chosen id carrying \n must not forge attribution lines.
                let logged_client = request_client_id.replace(['\n', '\r'], " ");
                let logged_command = command_id.replace(['\n', '\r'], " ");
                self.log_line(&format!(
                    "{type_name} requested by client {logged_client} (command {logged_command})"
                ));
                let response = response_success(Some(&command_id), &type_name, None);
                let mut lines = vec![response_line(&response)];
                // daemon_closing goes to every client before the exit.
                let closing = daemon_closing_shutdown_event();
                let _ = self.events.send((
                    ClientRouting::BroadcastExcept {
                        connection_id: connection_id.to_string(),
                    },
                    std::sync::Arc::new(closing.clone()),
                ));
                lines.push(closing);
                // Answer first, then shut down: the client receives the response and
                // daemon_closing before the stop pass can end the process. The gate flips
                // synchronously here, so no create dispatched after the shutdown can slip past it.
                *self.shutdown_owner.lock().unwrap() = Some(connection_id.to_string());
                self.shutting_down.store(true, Ordering::SeqCst);
                (lines, true)
            }
            DaemonCommand::RosterSubscribe { .. } => {
                let CommandCtx {
                    roster_subscribed,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                roster_subscribed.store(true, std::sync::atomic::Ordering::SeqCst);
                let response = self.handle_roster_subscribe(&command_id, &type_name).await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::RosterUnsubscribe { .. } => {
                let CommandCtx {
                    roster_subscribed,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                roster_subscribed.store(false, std::sync::atomic::Ordering::SeqCst);
                let response = Self::handle_roster_unsubscribe(&command_id, &type_name);
                (vec![response_line(&response)], false)
            }
            DaemonCommand::WorkerIdlePassivation {
                worker_token,
                idle_minutes,
                ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let response = self
                    .handle_worker_idle_passivation(
                        &command_id,
                        &type_name,
                        worker_token,
                        *idle_minutes,
                    )
                    .await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::WorkerRosterDelta {
                worker_token,
                summary,
                removed,
                sequence,
                worker_instance_id,
                ..
            } => {
                let CommandCtx {
                    command_id,
                    type_name,
                    ..
                } = ctx;
                let response = self
                    .handle_worker_roster_delta(
                        &command_id,
                        &type_name,
                        crate::supervisor_roster::WorkerRosterDelta {
                            worker_token: worker_token.clone(),
                            summary: summary.clone(),
                            removed: removed.clone().unwrap_or_default(),
                            sequence: *sequence,
                            worker_instance_id: worker_instance_id.clone(),
                        },
                    )
                    .await;
                (vec![response_line(&response)], false)
            }
            DaemonCommand::WorkerRegister { .. } => {
                let CommandCtx {
                    command,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Worker self-registration: rebuilds the roster entry from the worker's
                // own identity instead of routing to a session.
                let response = self
                    .handle_worker_register(&command_id, &type_name, command)
                    .await;
                (vec![response_line(&response)], false)
            }
            command => {
                self.execute_transport_command(CommandCtx { command, ..ctx })
                    .await
            }
        }
    }
}
