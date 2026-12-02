//! Subscription plan usage for the providers a router plugin can ask about.
//!
//! - `anthropic`: Claude OAuth, `GET https://api.anthropic.com/api/oauth/usage` (the endpoint
//!   Claude Code's `/usage` reads): `five_hour` and `seven_day` windows with `utilization`.
//! - `openai-codex`: ChatGPT OAuth, `GET https://chatgpt.com/backend-api/wham/usage` (the
//!   endpoint Codex CLI reads): `rate_limit` windows with `used_percent` and
//!   `limit_window_seconds`.
//!
//! Read-only; a result is cached for 60 s per provider.

use std::collections::HashMap;
use std::path::PathBuf;
use std::sync::{Mutex, PoisonError};
use std::time::{Duration, Instant};

use serde::Serialize;
use serde_json::Value;

use crate::auth::{AuthCredential, AuthStorage};

const CACHE_TTL: Duration = Duration::from_secs(60);
const FETCH_TIMEOUT: Duration = Duration::from_secs(3);
const ANTHROPIC_PROVIDER: &str = "anthropic";
const CODEX_PROVIDER: &str = "openai-codex";
const FIVE_HOURS_SECONDS: u64 = 5 * 3600;
const WEEK_SECONDS: u64 = 7 * 24 * 3600;

/// Plan usage as the plugin API's `PlanUsage` receives it.
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct PlanUsage {
    pub five_hour_used_percent: Option<f64>,
    pub weekly_used_percent: Option<f64>,
    pub five_hour_resets_at: Option<String>,
    pub weekly_resets_at: Option<String>,
}

type CacheKey = (PathBuf, String);
static CACHE: Mutex<Option<HashMap<CacheKey, (Instant, Option<PlanUsage>)>>> = Mutex::new(None);

/// Fetches plan usage with the credentials stored in one agent directory.
#[derive(Debug, Clone)]
pub struct PlanUsageSource {
    agent_dir: PathBuf,
}

impl PlanUsageSource {
    #[must_use]
    pub fn new(agent_dir: PathBuf) -> Self {
        Self { agent_dir }
    }

    /// Usage for `provider`; `Ok(None)` for a provider without a plan-usage source or without a
    /// stored OAuth login.
    ///
    /// # Errors
    ///
    /// The provider answered with a failure or an unreadable body.
    pub async fn usage(&self, provider: &str) -> Result<Option<PlanUsage>, String> {
        if provider != ANTHROPIC_PROVIDER && provider != CODEX_PROVIDER {
            return Ok(None);
        }
        let key = (self.agent_dir.clone(), provider.to_string());
        if let Some((fetched, usage)) = CACHE
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .as_ref()
            .and_then(|cache| cache.get(&key))
        {
            if fetched.elapsed() < CACHE_TTL {
                return Ok(usage.clone());
            }
        }
        let agent_dir = self.agent_dir.clone();
        let owned_provider = provider.to_string();
        let login = tokio::task::spawn_blocking(move || stored_login(&agent_dir, &owned_provider))
            .await
            .map_err(|error| error.to_string())??;
        let usage = match login {
            None => None,
            Some((token, account_id)) => {
                Some(fetch(provider, &token, account_id.as_deref()).await?)
            }
        };
        CACHE
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .get_or_insert_with(HashMap::new)
            .insert(key, (Instant::now(), usage.clone()));
        Ok(usage)
    }
}

/// The refreshed OAuth access token (and the ChatGPT account id) of a stored login.
fn stored_login(
    agent_dir: &std::path::Path,
    provider: &str,
) -> Result<Option<(String, Option<String>)>, String> {
    let mut auth = AuthStorage::create(agent_dir);
    let account_id = match auth.get_all().credential(provider) {
        Some(AuthCredential::Oauth { account_id, .. }) => account_id,
        _ => return Ok(None),
    };
    let token = auth
        .get_stored_oauth_api_key(provider)
        .map_err(|failure| format!("{provider} login could not be refreshed: {failure}"))?;
    Ok(token.map(|token| (token, account_id)))
}

async fn fetch(provider: &str, token: &str, account_id: Option<&str>) -> Result<PlanUsage, String> {
    let client = bh_ai::utils::tls::http_client_builder()
        .timeout(FETCH_TIMEOUT)
        .build()
        .map_err(|error| error.to_string())?;
    let request = if provider == ANTHROPIC_PROVIDER {
        client
            .get("https://api.anthropic.com/api/oauth/usage")
            .bearer_auth(token)
            .header("anthropic-beta", "oauth-2025-04-20")
    } else {
        let request = client
            .get("https://chatgpt.com/backend-api/wham/usage")
            .bearer_auth(token);
        match account_id {
            Some(account_id) => request.header("chatgpt-account-id", account_id),
            None => request,
        }
    };
    let response = request
        .send()
        .await
        .map_err(|error| format!("{provider} usage request failed: {error}"))?;
    let status = response.status();
    if !status.is_success() {
        return Err(format!("{provider} usage request returned HTTP {status}"));
    }
    let body: Value = response
        .json()
        .await
        .map_err(|error| format!("{provider} usage response is not JSON: {error}"))?;
    Ok(if provider == ANTHROPIC_PROVIDER {
        parse_anthropic(&body)
    } else {
        parse_codex(&body)
    })
}

fn parse_anthropic(body: &Value) -> PlanUsage {
    let window = |name: &str| {
        let window = body.get(name).filter(|window| window.is_object());
        (
            window
                .and_then(|w| w.get("utilization"))
                .and_then(Value::as_f64),
            window
                .and_then(|w| w.get("resets_at"))
                .and_then(Value::as_str)
                .map(str::to_string),
        )
    };
    let (five_hour_used_percent, five_hour_resets_at) = window("five_hour");
    let (weekly_used_percent, weekly_resets_at) = window("seven_day");
    PlanUsage {
        five_hour_used_percent,
        weekly_used_percent,
        five_hour_resets_at,
        weekly_resets_at,
    }
}

/// Codex names its windows `primary` and `secondary`; the plan decides which is the weekly one
/// (a plan with a single window reports the weekly one as primary), so windows classify by their
/// length.
fn parse_codex(body: &Value) -> PlanUsage {
    let mut usage = PlanUsage {
        five_hour_used_percent: None,
        weekly_used_percent: None,
        five_hour_resets_at: None,
        weekly_resets_at: None,
    };
    for name in ["primary_window", "secondary_window"] {
        let Some(window) = body
            .get("rate_limit")
            .and_then(|limit| limit.get(name))
            .filter(|window| window.is_object())
        else {
            continue;
        };
        let used = window.get("used_percent").and_then(Value::as_f64);
        let resets_at = window
            .get("reset_at")
            .and_then(Value::as_i64)
            .map(|seconds| crate::session::manager::format_iso(seconds * 1000));
        let seconds = window
            .get("limit_window_seconds")
            .and_then(Value::as_u64)
            .unwrap_or(WEEK_SECONDS);
        if seconds <= FIVE_HOURS_SECONDS {
            usage.five_hour_used_percent = used;
            usage.five_hour_resets_at = resets_at;
        } else {
            usage.weekly_used_percent = used;
            usage.weekly_resets_at = resets_at;
        }
    }
    usage
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn anthropic_windows_map_and_a_missing_window_is_none() {
        let body = json!({
            "five_hour": null,
            "seven_day": {"utilization": 73.0, "resets_at": "2026-12-04T02:00:00+00:00"},
        });
        assert_eq!(
            parse_anthropic(&body),
            PlanUsage {
                five_hour_used_percent: None,
                weekly_used_percent: Some(73.0),
                five_hour_resets_at: None,
                weekly_resets_at: Some("2026-12-04T02:00:00+00:00".to_string()),
            }
        );
    }

    #[test]
    fn codex_windows_classify_by_length() {
        let body = json!({"rate_limit": {
            "primary_window": {"used_percent": 12, "limit_window_seconds": 18000, "reset_at": 1_796_791_512},
            "secondary_window": {"used_percent": 40, "limit_window_seconds": 604_800, "reset_at": 1_797_000_000},
        }});
        let usage = parse_codex(&body);
        assert_eq!(usage.five_hour_used_percent, Some(12.0));
        assert_eq!(usage.weekly_used_percent, Some(40.0));
        let weekly_only = json!({"rate_limit": {
            "primary_window": {"used_percent": 100, "limit_window_seconds": 604_800, "reset_at": 1_796_791_512},
            "secondary_window": null,
        }});
        let usage = parse_codex(&weekly_only);
        assert_eq!(usage.five_hour_used_percent, None);
        assert_eq!(usage.weekly_used_percent, Some(100.0));
    }
}
