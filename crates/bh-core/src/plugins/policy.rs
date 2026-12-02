//! Plugin-defined session policies: the auto-compaction trigger (`@compaction_policy`) and the
//! tool-output reminder (`@tool_output_reminder`). A plugin is asked in a short-lived Python
//! process, once per plugin-file change and per (session, model), and the answer is cached.
//! Without a plugin the defaults apply and Python never starts.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::{Arc, Mutex, PoisonError};
use std::time::Duration;

use bh_types::ai::Model;
use bh_types::compaction::{is_valid_threshold_percent, DEFAULT_TOOL_OUTPUT_REMINDER_PERCENT};
use serde::Deserialize;
use serde_json::json;

use super::catalog::{fingerprint, plugin_dirs, Fingerprint};
use super::{plugin_python, RouteSession};

const POLICY_TIMEOUT: Duration = Duration::from_secs(10);

/// The automatic-compaction trigger. The lower of `threshold_percent` of the model's window and
/// `threshold_tokens` wins.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct CompactionPolicy {
    pub enabled: bool,
    pub threshold_percent: f64,
    pub threshold_tokens: Option<u64>,
}

impl Default for CompactionPolicy {
    fn default() -> Self {
        Self {
            enabled: true,
            threshold_percent: crate::session_engine::compaction::DEFAULT_THRESHOLD_PERCENT,
            threshold_tokens: None,
        }
    }
}

/// Where a provider refusal or safety rejection notice goes.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub enum ProviderBlockDelivery {
    /// The blocked reply and the recovery prompt show in chat.
    #[default]
    Show,
    /// No row in chat.
    Silence,
    /// A sanitized report goes to another session.
    Route,
}

/// The provider-rejection policy: the delivery mode and, for `Route`, the receiving session.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ProviderRejectionPolicy {
    pub delivery: ProviderBlockDelivery,
    pub target_session: Option<String>,
}

/// Everything the plugins decide for one session and model.
#[derive(Debug, Clone, PartialEq)]
pub struct SessionPolicies {
    pub compaction: CompactionPolicy,
    /// Share of the context window at which requests get a tool-output reminder; 0 is off.
    pub tool_output_reminder_percent: u8,
    pub provider_rejection: ProviderRejectionPolicy,
}

impl Default for SessionPolicies {
    fn default() -> Self {
        Self {
            compaction: CompactionPolicy::default(),
            tool_output_reminder_percent: DEFAULT_TOOL_OUTPUT_REMINDER_PERCENT,
            provider_rejection: ProviderRejectionPolicy::default(),
        }
    }
}

#[derive(Deserialize)]
struct Answer {
    compaction: Option<AnswerCompaction>,
    #[serde(rename = "toolOutputReminderPercent")]
    tool_output_reminder_percent: Option<i64>,
    #[serde(rename = "providerRejection")]
    provider_rejection: Option<AnswerRejection>,
    errors: Vec<AnswerError>,
}

#[derive(Deserialize)]
struct AnswerRejection {
    delivery: String,
    #[serde(rename = "targetSession")]
    target_session: Option<String>,
}

#[derive(Deserialize)]
struct AnswerCompaction {
    enabled: bool,
    #[serde(rename = "thresholdPercent")]
    threshold_percent: f64,
    #[serde(rename = "thresholdTokens")]
    threshold_tokens: Option<i64>,
}

#[derive(Deserialize)]
struct AnswerError {
    plugin: String,
    message: String,
}

type CacheKey = (Vec<PathBuf>, String, String);
type PolicyCache = HashMap<CacheKey, (Fingerprint, Arc<SessionPolicies>)>;
static CACHE: Mutex<Option<PolicyCache>> = Mutex::new(None);

/// One session's policy lookups: the session facts are fixed, the model follows the session.
pub struct PolicySource {
    python: PathBuf,
    env: Vec<(String, String)>,
    cwd: PathBuf,
    session: RouteSession,
    model: std::sync::RwLock<Option<Model>>,
}

impl PolicySource {
    #[must_use]
    pub fn new(cwd: PathBuf, session: RouteSession, model: Option<Model>) -> Self {
        Self::with_python(plugin_python(), Vec::new(), cwd, session, model)
    }

    /// A source that asks plugins through an explicit interpreter and environment (tests and
    /// embedders whose Python is not the kernel venv's).
    #[must_use]
    pub fn with_python(
        python: PathBuf,
        env: Vec<(String, String)>,
        cwd: PathBuf,
        session: RouteSession,
        model: Option<Model>,
    ) -> Self {
        Self {
            python,
            env,
            cwd,
            session,
            model: std::sync::RwLock::new(model),
        }
    }

    /// The session switched models.
    pub fn set_model(&self, model: &Model) {
        *self.model.write().unwrap_or_else(PoisonError::into_inner) = Some(model.clone());
    }

    /// The current policies. A plugin that fails is reported on stderr (once per plugin-file
    /// change) and the defaults apply for the failed policy.
    #[must_use]
    pub fn current(&self) -> Arc<SessionPolicies> {
        let model = self
            .model
            .read()
            .unwrap_or_else(PoisonError::into_inner)
            .clone();
        let dirs = plugin_dirs(Some(&self.cwd));
        let current = fingerprint(&dirs);
        let Some(model) = model.filter(|_| !current.is_empty()) else {
            return Arc::default();
        };
        let key = (
            dirs.clone(),
            self.session.session_id.clone(),
            format!(
                "{}/{}/{}/{}",
                model.provider, model.id, model.context_window, model.max_tokens
            ),
        );
        let mut cache = CACHE.lock().unwrap_or_else(PoisonError::into_inner);
        let cache = cache.get_or_insert_with(HashMap::new);
        if let Some((seen, policies)) = cache.get(&key) {
            if *seen == current {
                return Arc::clone(policies);
            }
        }
        let policies = Arc::new(evaluate(
            &self.python,
            &dirs,
            &self.env,
            &self.session,
            &model,
        ));
        cache.insert(key, (current, Arc::clone(&policies)));
        policies
    }
}

/// Ask the plugins; every failure is printed and falls back to the default of that policy.
fn evaluate(
    python: &Path,
    dirs: &[PathBuf],
    env: &[(String, String)],
    session: &RouteSession,
    model: &Model,
) -> SessionPolicies {
    let answer = match ask(python, dirs, env, session, model) {
        Ok(answer) => answer,
        Err(error) => {
            eprintln!("plugin policies could not be evaluated: {error}");
            return SessionPolicies::default();
        }
    };
    for error in &answer.errors {
        eprintln!("plugin {}: {}", error.plugin, error.message);
    }
    let mut policies = SessionPolicies::default();
    if let Some(compaction) = answer.compaction {
        let tokens = compaction
            .threshold_tokens
            .map(|tokens| u64::try_from(tokens).ok());
        if is_valid_threshold_percent(compaction.threshold_percent) && tokens != Some(None) {
            policies.compaction = CompactionPolicy {
                enabled: compaction.enabled,
                threshold_percent: compaction.threshold_percent,
                threshold_tokens: tokens.flatten().filter(|tokens| *tokens > 0),
            };
        } else {
            eprintln!(
                "plugin compaction policy ignored: threshold_percent must be 1-100 and threshold_tokens a positive integer or None"
            );
        }
    }
    if let Some(percent) = answer.tool_output_reminder_percent {
        match u8::try_from(percent).ok().filter(|percent| *percent <= 100) {
            Some(percent) => policies.tool_output_reminder_percent = percent,
            None => eprintln!("plugin tool_output_reminder ignored: it must return 0-100 or None"),
        }
    }
    if let Some(rejection) = answer.provider_rejection {
        let delivery = match rejection.delivery.as_str() {
            "show" => Some(ProviderBlockDelivery::Show),
            "silence" => Some(ProviderBlockDelivery::Silence),
            "route" => Some(ProviderBlockDelivery::Route),
            _ => None,
        };
        match delivery {
            Some(delivery) => {
                policies.provider_rejection = ProviderRejectionPolicy {
                    delivery,
                    target_session: rejection
                        .target_session
                        .map(|target| target.trim().to_owned())
                        .filter(|target| !target.is_empty()),
                };
            }
            None => eprintln!(
                "plugin provider_rejection ignored: delivery must be \"show\", \"silence\" or \"route\""
            ),
        }
    }
    policies
}

fn ask(
    python: &Path,
    dirs: &[PathBuf],
    env: &[(String, String)],
    session: &RouteSession,
    model: &Model,
) -> Result<Answer, String> {
    let request = json!({
        "session": session,
        "model": {
            "provider": model.provider,
            "id": model.id,
            "context_window": model.context_window,
            "max_tokens": model.max_tokens,
        },
    });
    let mut command = Command::new(python);
    command.args(["-m", "beehive_plugin.host", "policy", "--request"]);
    command.arg(request.to_string());
    for dir in dirs {
        command.arg("--dir").arg(dir);
    }
    command.envs(env.iter().map(|(key, value)| (key, value)));
    let out = super::catalog::run_with_timeout(command, POLICY_TIMEOUT)?;
    serde_json::from_str(&out).map_err(|error| format!("unreadable policy answer: {error}"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn session() -> RouteSession {
        RouteSession {
            active_id: String::new(),
            session_id: "s".into(),
            cwd: "/".into(),
            name: None,
            depth: 0,
            is_subagent: false,
        }
    }

    fn model() -> Model {
        crate::plugins::catalog::model_of(crate::plugins::catalog::ListedModel::for_test("m", 1000))
    }

    /// Plugin constants decide the policies from the model; a hook that returns None turns the
    /// reminder off; a file without hooks leaves the defaults.
    #[test]
    fn plugins_decide_compaction_and_reminder() {
        let (python, env) = crate::plugins::test_python();
        let dir = tempfile::tempdir().unwrap();
        let dirs = [dir.path().to_path_buf()];
        std::fs::write(dir.path().join("none.py"), "x = 1\n").unwrap();
        assert_eq!(
            evaluate(&python, &dirs, &env, &session(), &model()),
            SessionPolicies::default()
        );
        std::fs::write(
            dir.path().join("p.py"),
            "from beehive_plugin import *\n@compaction_policy\ndef c(ctx):\n    return CompactionPolicy(enabled=False, threshold_percent=80, threshold_tokens=ctx.model.context_window // 2)\n@tool_output_reminder\ndef r(ctx):\n    return None\n@provider_rejection\ndef x(ctx):\n    return ProviderRejection(delivery='route', target_session=' hr ')\n",
        )
        .unwrap();
        assert_eq!(
            evaluate(&python, &dirs, &env, &session(), &model()),
            SessionPolicies {
                compaction: CompactionPolicy {
                    enabled: false,
                    threshold_percent: 80.0,
                    threshold_tokens: Some(500),
                },
                tool_output_reminder_percent: 0,
                provider_rejection: ProviderRejectionPolicy {
                    delivery: ProviderBlockDelivery::Route,
                    target_session: Some("hr".into()),
                },
            }
        );
    }
}
