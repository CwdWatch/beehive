//! The plugin host process: one per session, started lazily, speaking JSON lines on stdio.

use std::path::PathBuf;
use std::process::Stdio;
use std::time::Duration;

use serde::Serialize;
use serde_json::{json, Value};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader, Lines};
use tokio::process::{Child, ChildStdin, ChildStdout, Command};

use super::PlanUsageSource;

/// A route call that takes longer fails the turn.
pub const ROUTE_TIMEOUT: Duration = Duration::from_secs(5);

/// A hook call that takes longer is dropped (the hook adds nothing for that request).
pub const HOOK_TIMEOUT: Duration = Duration::from_secs(2);

#[derive(Debug, Clone, Serialize)]
pub struct RouteSession {
    pub active_id: String,
    pub session_id: String,
    pub cwd: String,
    pub name: Option<String>,
    pub depth: u32,
    pub is_subagent: bool,
}

#[derive(Debug, Clone, Serialize)]
pub struct RouteTurn {
    pub estimated_input_tokens: u64,
    pub has_images: bool,
}

/// What `route(ctx)` sees, for the router model `model` (its plugin id).
#[derive(Debug, Clone, Serialize)]
pub struct RouteRequest {
    pub model: String,
    pub session: RouteSession,
    pub turn: RouteTurn,
    pub available: Vec<String>,
}

/// Why a route call failed; it names the plugin file when the plugin raised.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PluginRouteError(String);

impl std::fmt::Display for PluginRouteError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&self.0)
    }
}

impl std::error::Error for PluginRouteError {}

struct Running {
    child: Child,
    stdin: ChildStdin,
    lines: Lines<BufReader<ChildStdout>>,
    next_id: u64,
}

/// Client of the plugin host process. The process starts on the first route call, is restarted
/// after a timeout or crash, and re-imports a plugin file whenever it changes on disk.
pub struct PluginHost {
    python: PathBuf,
    dirs: Vec<PathBuf>,
    env: Vec<(String, String)>,
    running: tokio::sync::Mutex<Option<Running>>,
}

impl PluginHost {
    #[must_use]
    pub fn new(project_cwd: Option<&std::path::Path>) -> Self {
        Self::with_python(
            super::plugin_python(),
            super::plugin_dirs(project_cwd),
            Vec::new(),
        )
    }

    /// A host with an explicit interpreter and extra environment (tests and embedders whose
    /// Python is not the kernel venv's).
    #[must_use]
    pub fn with_python(python: PathBuf, dirs: Vec<PathBuf>, env: Vec<(String, String)>) -> Self {
        Self {
            python,
            dirs,
            env,
            running: tokio::sync::Mutex::new(None),
        }
    }

    fn spawn(&self) -> Result<Running, PluginRouteError> {
        let mut command = Command::new(&self.python);
        command.args(["-m", "beehive_plugin.host", "serve"]);
        for dir in &self.dirs {
            command.arg("--dir").arg(dir);
        }
        let mut child = command
            .envs(self.env.iter().map(|(key, value)| (key, value)))
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .kill_on_drop(true)
            .spawn()
            .map_err(|error| {
                PluginRouteError(format!(
                    "plugin host could not start ({}): {error}",
                    self.python.display()
                ))
            })?;
        let stdin = child.stdin.take().expect("piped stdin");
        let stdout = child.stdout.take().expect("piped stdout");
        Ok(Running {
            child,
            stdin,
            lines: BufReader::new(stdout).lines(),
            next_id: 0,
        })
    }

    /// Ask the plugin which model serves this turn (`provider/model-id`).
    ///
    /// # Errors
    ///
    /// The plugin raised, returned something that is not `provider/model-id`, timed out after
    /// [`ROUTE_TIMEOUT`], or the host process died.
    ///
    /// # Panics
    ///
    /// Never: the process slot is filled just before it is read.
    #[tracing::instrument(skip_all, fields(router = %request.model))]
    pub async fn route(
        &self,
        request: &RouteRequest,
        usage: &PlanUsageSource,
    ) -> Result<String, PluginRouteError> {
        let result = self
            .call(
                "route",
                json!(request),
                "router plugin",
                ROUTE_TIMEOUT,
                Some(usage),
            )
            .await?;
        result["model"]
            .as_str()
            .map(str::to_string)
            .ok_or_else(|| PluginRouteError("plugin host reply has no model".to_string()))
    }

    /// Run the plugins' `hook` handlers (`model_request`, ...) with `context`. Every plugin file
    /// that registered the hook runs, in plugin-file order. Without plugin files the host
    /// never starts and the answer is empty.
    ///
    /// # Errors
    ///
    /// The host process failed or did not answer within [`HOOK_TIMEOUT`]. A handler that raised
    /// is not an error: it is listed in [`HookAnswer::errors`].
    #[tracing::instrument(skip(self, context))]
    pub async fn run_hook(
        &self,
        hook: &str,
        context: Value,
    ) -> Result<HookAnswer, PluginRouteError> {
        if super::catalog::fingerprint(&self.dirs).is_empty() {
            return Ok(HookAnswer::default());
        }
        let result = self
            .call(
                "hook",
                json!({"hook": hook, "context": context}),
                &format!("{hook} hook plugin"),
                HOOK_TIMEOUT,
                None,
            )
            .await?;
        serde_json::from_value(result)
            .map_err(|error| PluginRouteError(format!("unreadable {hook} hook answer: {error}")))
    }

    async fn call(
        &self,
        method: &str,
        params: Value,
        label: &str,
        timeout: Duration,
        usage: Option<&PlanUsageSource>,
    ) -> Result<Value, PluginRouteError> {
        let mut slot = self.running.lock().await;
        if slot.is_none() {
            *slot = Some(self.spawn()?);
        }
        let running = slot.as_mut().expect("spawned above");
        running.next_id += 1;
        let id = running.next_id;
        let outcome = tokio::time::timeout(
            timeout,
            exchange(running, id, method, &params, label, usage),
        )
        .await
        .unwrap_or_else(|_| {
            Err(Failure::Host(format!(
                "{label} timed out after {}s",
                timeout.as_secs_f64()
            )))
        });
        match outcome {
            Ok(result) => Ok(result),
            Err(Failure::Plugin(message)) => Err(PluginRouteError(message)),
            Err(Failure::Host(message)) => {
                // The process is in an unknown state: the next call starts a fresh one.
                if let Some(mut dead) = slot.take() {
                    let _ = dead.child.kill().await;
                }
                Err(PluginRouteError(message))
            }
        }
    }
}

/// What the plugins answered to one hook: one value per handler that returned something, and
/// one message per handler that raised.
#[derive(Debug, Default, Clone, PartialEq, serde::Deserialize)]
pub struct HookAnswer {
    pub results: Vec<Value>,
    pub errors: Vec<String>,
}

enum Failure {
    /// The plugin reported an error; the host process is fine.
    Plugin(String),
    /// The host process or its protocol failed.
    Host(String),
}

async fn exchange(
    running: &mut Running,
    id: u64,
    method: &str,
    params: &Value,
    label: &str,
    usage: Option<&PlanUsageSource>,
) -> Result<Value, Failure> {
    let host_failure =
        |error: std::io::Error| Failure::Host(format!("plugin host failed: {error}"));
    write_line(
        &mut running.stdin,
        &json!({"id": id, "method": method, "params": params}),
    )
    .await
    .map_err(host_failure)?;
    loop {
        let line = running
            .lines
            .next_line()
            .await
            .map_err(host_failure)?
            .ok_or_else(|| Failure::Host("plugin host exited unexpectedly".to_string()))?;
        let message: Value = serde_json::from_str(&line).map_err(|error| {
            Failure::Host(format!("plugin host sent unreadable output: {error}"))
        })?;
        if let (Some("usage"), Some(usage)) = (message.get("method").and_then(Value::as_str), usage)
        {
            let provider = message["params"]["provider"].as_str().unwrap_or_default();
            let reply = match usage.usage(provider).await {
                Ok(usage) => json!({"id": message["id"], "result": usage}),
                Err(error) => json!({"id": message["id"], "error": error}),
            };
            write_line(&mut running.stdin, &reply)
                .await
                .map_err(host_failure)?;
            continue;
        }
        if message["id"] != json!(id) {
            continue;
        }
        if let Some(error) = message.get("error") {
            let text = error["message"].as_str().unwrap_or("unknown plugin error");
            return Err(Failure::Plugin(match error["plugin"].as_str() {
                Some(plugin) if !plugin.is_empty() => {
                    format!("{label} {plugin} failed: {text}")
                }
                _ => format!("{label} failed: {text}"),
            }));
        }
        return Ok(message["result"].clone());
    }
}

async fn write_line(stdin: &mut ChildStdin, message: &Value) -> std::io::Result<()> {
    let mut line = message.to_string();
    line.push('\n');
    stdin.write_all(line.as_bytes()).await?;
    stdin.flush().await
}

#[cfg(test)]
mod tests {
    use super::*;

    fn request(model: &str) -> RouteRequest {
        RouteRequest {
            model: model.to_string(),
            session: RouteSession {
                active_id: "a".into(),
                session_id: "s".into(),
                cwd: "/work".into(),
                name: None,
                depth: 0,
                is_subagent: false,
            },
            turn: RouteTurn {
                estimated_input_tokens: 1234,
                has_images: false,
            },
            available: vec!["anthropic/claude-opus-5-5".to_string()],
        }
    }

    fn host(dir: &std::path::Path, source: &str) -> PluginHost {
        let (python, env) = super::super::test_python();
        std::fs::write(dir.join("p.py"), source).unwrap();
        PluginHost::with_python(python, vec![dir.to_path_buf()], env)
    }

    /// The route function sees the request, the answer is its return value, and a plugin file
    /// edit takes effect on the next call without restarting anything.
    #[tokio::test]
    async fn route_answers_from_the_plugin_and_reloads_on_change() {
        let dir = tempfile::tempdir().unwrap();
        let source = "from beehive_plugin import router_model\n@router_model(id='r')\ndef route(ctx):\n    return f'p/{ctx.turn.estimated_input_tokens}-{ctx.available[0]}'\n";
        let host = host(dir.path(), source);
        let usage = PlanUsageSource::new(dir.path().to_path_buf());
        assert_eq!(
            host.route(&request("r"), &usage).await.unwrap(),
            "p/1234-anthropic/claude-opus-5-5"
        );
        std::fs::write(
            dir.path().join("p.py"),
            source.replace("return f'p/", "return f'q/"),
        )
        .unwrap();
        assert_eq!(
            host.route(&request("r"), &usage).await.unwrap(),
            "q/1234-anthropic/claude-opus-5-5"
        );
    }

    /// A raising plugin fails the call naming the file and the exception's last line, and the
    /// host keeps serving afterwards.
    #[tokio::test]
    async fn plugin_exception_names_the_plugin_and_the_last_traceback_line() {
        let dir = tempfile::tempdir().unwrap();
        let source = "from beehive_plugin import router_model\n@router_model(id='r')\ndef route(ctx):\n    raise KeyError('nope')\n";
        let host = host(dir.path(), source);
        let usage = PlanUsageSource::new(dir.path().to_path_buf());
        let error = host.route(&request("r"), &usage).await.unwrap_err();
        assert_eq!(
            error.to_string(),
            format!(
                "router plugin {} failed: KeyError: 'nope'",
                dir.path().join("p.py").display()
            )
        );
        assert!(host.route(&request("r"), &usage).await.is_err());
    }
}
