//! The hooks a session offers its plugins. One [`SessionPlugins`] per session owns the
//! persistent plugin host and runs a named hook with the session and model facts.
//! Hooks never fail the caller: a failure is logged once per hook and the hook answers nothing.

use std::collections::HashSet;
use std::sync::{Mutex, PoisonError};

use serde::Serialize;
use serde_json::{json, Value};

use super::{PluginHost, RouteSession};

/// The model a hook was asked about; a router model reports its declared limits.
#[derive(Debug, Clone, Copy, Serialize)]
pub struct ModelFacts<'a> {
    pub provider: &'a str,
    pub id: &'a str,
    pub context_window: u64,
    pub max_tokens: u64,
}

pub struct SessionPlugins {
    host: PluginHost,
    session: RouteSession,
    reported: Mutex<HashSet<String>>,
}

impl SessionPlugins {
    #[must_use]
    pub fn new(host: PluginHost, session: RouteSession) -> Self {
        Self {
            host,
            session,
            reported: Mutex::new(HashSet::new()),
        }
    }

    /// Run `hook` in every plugin that registered it; `facts` is a JSON object that the session
    /// and model facts are added to. Returns the values the handlers returned, in plugin-file
    /// order.
    pub async fn run(&self, hook: &str, model: ModelFacts<'_>, mut facts: Value) -> Vec<Value> {
        facts["session"] = json!(self.session);
        facts["model"] = json!(model);
        let failures = match self.host.run_hook(hook, facts).await {
            Ok(answer) => {
                self.report(hook, &answer.errors);
                return answer.results;
            }
            Err(error) => vec![error.to_string()],
        };
        self.report(hook, &failures);
        Vec::new()
    }

    fn report(&self, hook: &str, errors: &[String]) {
        if !errors.is_empty()
            && self
                .reported
                .lock()
                .unwrap_or_else(PoisonError::into_inner)
                .insert(hook.to_string())
        {
            eprintln!("{hook} plugin hook: {}", errors.join("; "));
        }
    }
}
