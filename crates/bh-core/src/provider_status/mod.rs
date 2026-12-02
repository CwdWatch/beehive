//! What Beehive knows about each signed-in provider: login kind, account, plan, usage
//! windows, balance, and the models its login unlocks. Powers the web home page's provider
//! panel through the daemon's `get_provider_status`.
//!
//! Every provider is fetched in parallel under a short deadline; a failed provider reports its
//! own error and never fails the others. The result is cached for 60 s per agent directory.
//! Read-only: the only write is the OAuth token refresh a stored login already performs.
//!
//! Anthropic's Cyber Verification Program status is not shown: none of the account, profile,
//! roles, usage or model-list endpoints a Claude login can read carries a signal for it.

mod fetchers;

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::{Mutex, PoisonError};
use std::time::{Duration, Instant};

use base64::Engine as _;
use futures::future::join_all;
use serde::Serialize;
use serde_json::Value;

use crate::auth::{AuthCredential, AuthStorage};
use crate::plugins::{PlanUsage, PlanUsageSource};

const CACHE_TTL: Duration = Duration::from_secs(60);
const PROVIDER_DEADLINE: Duration = Duration::from_secs(5);
const ANTHROPIC: &str = "anthropic";
const CODEX: &str = "openai-codex";

/// How a provider is signed in.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum LoginKind {
    Oauth,
    ApiKey,
}

/// Whether the stored login works.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum ProviderState {
    /// The provider accepted the login.
    Ok,
    /// A key is stored, but this provider has no cheap check.
    Unverified,
    /// The OAuth login could not be refreshed: sign in again.
    Expired,
    /// The provider rejected the login or could not be reached.
    Error,
}

/// One usage window: percent used and when it resets (ISO 8601).
#[derive(Debug, Clone, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct UsageWindow {
    pub used_percent: f64,
    pub resets_at: Option<String>,
}

/// Money left on an API-key account.
#[derive(Debug, Clone, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Balance {
    pub amount: f64,
    pub currency: String,
}

/// A labeled fact with no fixed place in the card.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct Detail {
    pub label: String,
    pub value: String,
}

/// Everything known about one signed-in provider.
#[derive(Debug, Clone, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProviderStatus {
    pub id: String,
    pub login: LoginKind,
    pub state: ProviderState,
    /// Why the state is `expired` or `error`.
    pub message: Option<String>,
    pub account: Option<String>,
    pub plan: Option<String>,
    pub five_hour: Option<UsageWindow>,
    pub weekly: Option<UsageWindow>,
    pub balance: Option<Balance>,
    /// Models of this provider the registry offers.
    pub model_count: usize,
    /// Codex models with Daybreak Blue access; `None` for other providers.
    pub daybreak_blue_models: Option<Vec<String>>,
    pub details: Vec<Detail>,
}

impl ProviderStatus {
    fn new(id: &str, login: LoginKind) -> Self {
        Self {
            id: id.to_string(),
            login,
            state: ProviderState::Ok,
            message: None,
            account: None,
            plan: None,
            five_hour: None,
            weekly: None,
            balance: None,
            model_count: 0,
            daybreak_blue_models: None,
            details: Vec::new(),
        }
    }

    fn fail(&mut self, state: ProviderState, message: String) {
        self.state = state;
        self.message = Some(message);
    }

    fn apply_usage(&mut self, usage: PlanUsage) {
        let window = |used: Option<f64>, resets_at: Option<String>| {
            used.map(|used_percent| UsageWindow {
                used_percent,
                resets_at,
            })
        };
        self.five_hour = window(usage.five_hour_used_percent, usage.five_hour_resets_at);
        self.weekly = window(usage.weekly_used_percent, usage.weekly_resets_at);
    }
}

/// Whether a request may be answered from the 60 s cache.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum CachePolicy {
    UseCache,
    Refetch,
}

type CacheEntry = (Instant, Vec<ProviderStatus>);
static CACHE: Mutex<Option<HashMap<PathBuf, CacheEntry>>> = Mutex::new(None);

/// The status of every provider with a stored login in `agent_dir`, in `auth.json` order.
pub async fn provider_statuses(agent_dir: &Path, policy: CachePolicy) -> Vec<ProviderStatus> {
    if policy == CachePolicy::UseCache {
        if let Some((fetched, rows)) = CACHE
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .as_ref()
            .and_then(|cache| cache.get(agent_dir))
        {
            if fetched.elapsed() < CACHE_TTL {
                return rows.clone();
            }
        }
    }
    let rows = fetch_all(agent_dir).await;
    CACHE
        .lock()
        .unwrap_or_else(PoisonError::into_inner)
        .get_or_insert_with(HashMap::new)
        .insert(agent_dir.to_path_buf(), (Instant::now(), rows.clone()));
    rows
}

async fn fetch_all(agent_dir: &Path) -> Vec<ProviderStatus> {
    let dir = agent_dir.to_path_buf();
    let Ok((logins, model_counts)) = tokio::task::spawn_blocking(move || stored_logins(&dir)).await
    else {
        return Vec::new();
    };
    let usage = PlanUsageSource::new(agent_dir.to_path_buf());
    join_all(logins.into_iter().map(|login| {
        let usage = usage.clone();
        let model_count = model_counts.get(&login.id).copied().unwrap_or(0);
        async move {
            let mut status = ProviderStatus::new(&login.id, login.kind);
            status.model_count = model_count;
            if tokio::time::timeout(PROVIDER_DEADLINE, fill(&mut status, &login, &usage))
                .await
                .is_err()
            {
                status.fail(
                    ProviderState::Error,
                    "The provider did not answer in time".to_string(),
                );
            }
            status
        }
    }))
    .await
}

/// A stored login with the secret needed to query its provider.
struct Login {
    id: String,
    kind: LoginKind,
    /// OAuth access token or API key; `None` when the OAuth refresh failed or the key does not
    /// resolve.
    secret: Result<String, (ProviderState, String)>,
}

/// The stored logins in `auth.json` order with their refreshed secrets, and the registry's
/// model count per provider.
fn stored_logins(agent_dir: &Path) -> (Vec<Login>, HashMap<String, usize>) {
    let mut auth = AuthStorage::create(agent_dir);
    let mut model_counts = HashMap::new();
    let registry = crate::models::ModelRegistry::create(
        AuthStorage::create(agent_dir),
        agent_dir.join("models.json"),
    );
    for model in registry.get_available() {
        *model_counts.entry(model.provider.clone()).or_insert(0) += 1;
    }
    let data = auth.get_all();
    let logins = data
        .0
        .keys()
        .filter_map(|id| {
            let (kind, secret) = match data.credential(id)? {
                AuthCredential::Oauth { .. } => (
                    LoginKind::Oauth,
                    match auth.get_stored_oauth_api_key(id) {
                        Ok(Some(token)) => Ok(token),
                        Ok(None) => Err((ProviderState::Expired, "Sign in again".to_string())),
                        Err(failure) => Err((
                            ProviderState::Expired,
                            format!("The login could not be refreshed: {failure}"),
                        )),
                    },
                ),
                AuthCredential::ApiKey { .. } => (
                    LoginKind::ApiKey,
                    auth.get_api_key(id).ok_or_else(|| {
                        (
                            ProviderState::Error,
                            "The stored key does not resolve".to_string(),
                        )
                    }),
                ),
                AuthCredential::McpStaticToken { .. } => return None,
            };
            Some(Login {
                id: id.clone(),
                kind,
                secret,
            })
        })
        .collect();
    (logins, model_counts)
}

async fn fill(status: &mut ProviderStatus, login: &Login, usage: &PlanUsageSource) {
    let secret = match &login.secret {
        Ok(secret) => secret,
        Err((state, message)) => {
            status.fail(*state, message.clone());
            return;
        }
    };
    match (login.id.as_str(), login.kind) {
        (ANTHROPIC, LoginKind::Oauth) => {
            let (profile, plan_usage) =
                futures::join!(fetchers::anthropic_profile(secret), usage.usage(ANTHROPIC));
            match profile {
                Ok(profile) => profile.apply(status),
                Err(message) => status.fail(ProviderState::Error, message),
            }
            apply_plan_usage(status, plan_usage);
        }
        (CODEX, LoginKind::Oauth) => {
            let claims = token_claims(secret);
            status.account = claims.email;
            status.plan = claims.plan;
            let (plan_usage, daybreak) =
                futures::join!(usage.usage(CODEX), bh_ai::codex_daybreak_model_ids(secret));
            status.daybreak_blue_models = Some(daybreak);
            apply_plan_usage(status, plan_usage);
        }
        (_, LoginKind::Oauth) => status.state = ProviderState::Unverified,
        (id, LoginKind::ApiKey) => match fetchers::api_key_account(id, secret).await {
            Ok(Some(account)) => account.apply(status),
            Ok(None) => status.state = ProviderState::Unverified,
            Err(message) => status.fail(ProviderState::Error, message),
        },
    }
}

fn apply_plan_usage(status: &mut ProviderStatus, usage: Result<Option<PlanUsage>, String>) {
    match usage {
        Ok(Some(usage)) => status.apply_usage(usage),
        Ok(None) => {}
        Err(message) => {
            if status.state == ProviderState::Ok {
                status.fail(ProviderState::Error, message);
            }
        }
    }
}

/// Identity claims of a `ChatGPT` access token.
#[derive(Debug, Default, PartialEq, Eq)]
struct TokenClaims {
    email: Option<String>,
    plan: Option<String>,
}

fn token_claims(token: &str) -> TokenClaims {
    let claims: Option<Value> = token
        .split('.')
        .nth(1)
        .and_then(|payload| {
            base64::engine::general_purpose::URL_SAFE_NO_PAD
                .decode(payload)
                .ok()
        })
        .and_then(|bytes| serde_json::from_slice(&bytes).ok());
    let text = |path: [&str; 2]| {
        claims
            .as_ref()
            .and_then(|claims| claims.get(path[0]))
            .and_then(|section| section.get(path[1]))
            .and_then(Value::as_str)
            .map(str::to_string)
    };
    TokenClaims {
        email: text(["https://api.openai.com/profile", "email"]),
        plan: text(["https://api.openai.com/auth", "chatgpt_plan_type"]),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn chatgpt_token_claims_carry_email_and_plan() {
        let payload = base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(
            r#"{"https://api.openai.com/profile":{"email":"a@b.c"},"https://api.openai.com/auth":{"chatgpt_plan_type":"pro"}}"#,
        );
        assert_eq!(
            token_claims(&format!("h.{payload}.s")),
            TokenClaims {
                email: Some("a@b.c".to_string()),
                plan: Some("pro".to_string()),
            }
        );
        assert_eq!(token_claims("not-a-jwt"), TokenClaims::default());
    }
}
