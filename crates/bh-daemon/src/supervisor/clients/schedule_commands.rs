use super::{Arc, CommandCtx, DaemonCommand, Supervisor, Value};

impl Supervisor {
    /// Cron, heartbeat, and agent-message commands; any other command routes to its worker.
    pub(super) async fn execute_schedule_command(
        self: &Arc<Self>,
        ctx: CommandCtx<'_>,
    ) -> (Vec<Value>, bool) {
        match ctx.command {
            DaemonCommand::AgentMessagesStatus {
                active_session_id, ..
            } if active_session_id.is_none() => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Selector-less `agent_messages_status`: the first live worker answers,
                // else the TS empty-status object.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_agent_messages_status_broadcast(
                    command,
                    &client_id,
                    &command_id,
                    &type_name,
                )
                .await
            }
            DaemonCommand::ListAgentPeers { .. } => {
                let CommandCtx {
                    command,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // `list_agent_peers`: the worker-token-authenticated peer roster.
                self.handle_list_agent_peers(command, &command_id, &type_name)
                    .await
            }
            DaemonCommand::CronList {
                active_session_id, ..
            } if active_session_id.is_none() => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Selector-less `cron_list`: merge the live workers' jobs with the passive ones.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_cron_list_catalog(command, &client_id, &command_id, &type_name)
                    .await
            }
            DaemonCommand::HeartbeatsList {
                active_session_id, ..
            } if active_session_id.is_none() => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Selector-less `heartbeats_list`: the merged heartbeat catalog.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_heartbeats_list_catalog(command, &client_id, &command_id, &type_name)
                    .await
            }
            DaemonCommand::CronCancel {
                active_session_id, ..
            } if active_session_id.is_none() => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Selector-less `cron_cancel`: the owner-worker search, then the passive
                // store, then the TS error.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_cron_cancel_catalog(command, &client_id, &command_id, &type_name)
                    .await
            }
            DaemonCommand::HeartbeatManage { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // `heartbeat_manage`: passive jobs are managed against their durable store,
                // live ones route to their worker.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_heartbeat_manage_catalog(
                    command,
                    &client_id,
                    attached,
                    &command_id,
                    &type_name,
                )
                .await
            }
            DaemonCommand::CronAdd { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // `cron_add`: the routed add plus the ownership promotion the command may
                // ask for.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_cron_add_catalog(command, &client_id, attached, &command_id, &type_name)
                    .await
            }
            DaemonCommand::HeartbeatSet { .. } => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    attached,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // `heartbeat_set`: the same forward-and-promote path as `cron_add`.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_heartbeat_set_catalog(
                    command,
                    &client_id,
                    attached,
                    &command_id,
                    &type_name,
                )
                .await
            }
            DaemonCommand::AgentMessagesPause {
                active_session_id, ..
            }
            | DaemonCommand::AgentMessagesResume {
                active_session_id, ..
            } if active_session_id.is_none() => {
                let CommandCtx {
                    command,
                    effective_client_id,
                    command_id,
                    type_name,
                    ..
                } = ctx;
                // Selector-less pause/resume: the broadcast to every live worker.
                let client_id = effective_client_id.lock().unwrap().clone();
                self.handle_agent_messages_pause_resume_broadcast(
                    command,
                    &client_id,
                    &command_id,
                    &type_name,
                )
                .await
            }
            command => {
                let CommandCtx {
                    effective_client_id,
                    attached,
                    command_id,
                    type_name,
                    stream,
                    ..
                } = ctx;
                let client_id = effective_client_id.lock().unwrap().clone();
                self.route_client_command(
                    command,
                    &client_id,
                    attached,
                    command_id,
                    type_name,
                    Some(stream),
                )
                .await
            }
        }
    }
}
