//! The per-provider account endpoints behind the provider panel. Each fetcher is one
//! read-only GET; the parsers take the recorded JSON shape.

use serde_json::Value;

use super::{Balance, Detail, ProviderStatus};

const REQUEST_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(4);

fn detail(label: &str, value: impl Into<String>) -> Detail {
    Detail {
        label: label.to_string(),
        value: value.into(),
    }
}

async fn get_json(
    url: &str,
    request: impl FnOnce(reqwest::RequestBuilder) -> reqwest::RequestBuilder,
) -> Result<Value, String> {
    let client = bh_ai::utils::tls::http_client_builder()
        .timeout(REQUEST_TIMEOUT)
        .build()
        .map_err(|error| error.to_string())?;
    let response = request(client.get(url))
        .send()
        .await
        .map_err(|error| format!("Request failed: {error}"))?;
    let status = response.status();
    if status == reqwest::StatusCode::UNAUTHORIZED || status == reqwest::StatusCode::FORBIDDEN {
        return Err(format!("The login was rejected (HTTP {status})"));
    }
    if !status.is_success() {
        return Err(format!("The provider answered HTTP {status}"));
    }
    response
        .json()
        .await
        .map_err(|error| format!("The answer is not JSON: {error}"))
}

/// What the Claude OAuth profile endpoint reports about the account.
#[derive(Debug, Default, PartialEq, Eq)]
pub(super) struct AnthropicProfile {
    email: Option<String>,
    plan: Option<String>,
    details: Vec<Detail>,
}

impl AnthropicProfile {
    pub(super) fn apply(self, status: &mut ProviderStatus) {
        status.account = self.email;
        status.plan = self.plan;
        status.details.extend(self.details);
    }
}

/// `GET /api/oauth/profile`, the endpoint Claude Code reads for the signed-in account.
pub(super) async fn anthropic_profile(token: &str) -> Result<AnthropicProfile, String> {
    let body = get_json("https://api.anthropic.com/api/oauth/profile", |request| {
        request
            .bearer_auth(token)
            .header("anthropic-beta", "oauth-2025-04-20")
    })
    .await?;
    Ok(parse_anthropic_profile(&body))
}

fn parse_anthropic_profile(body: &Value) -> AnthropicProfile {
    let text = |section: &str, key: &str| {
        body.get(section)
            .and_then(|section| section.get(key))
            .and_then(Value::as_str)
            .map(str::to_string)
    };
    let mut details = Vec::new();
    if let Some(tier) = text("organization", "rate_limit_tier") {
        details.push(detail("Rate-limit tier", tier));
    }
    if let Some(subscription) = text("organization", "subscription_status") {
        details.push(detail("Subscription", subscription));
    }
    if let Some(extra) = body
        .get("organization")
        .and_then(|organization| organization.get("has_extra_usage_enabled"))
        .and_then(Value::as_bool)
    {
        details.push(detail("Extra usage", if extra { "on" } else { "off" }));
    }
    AnthropicProfile {
        email: text("account", "email"),
        plan: text("organization", "plan_display_name")
            .or_else(|| text("organization", "organization_type")),
        details,
    }
}

/// What an API-key provider reports about its account.
#[derive(Debug, Default, PartialEq)]
pub(super) struct ApiAccount {
    balance: Option<Balance>,
    details: Vec<Detail>,
}

impl ApiAccount {
    pub(super) fn apply(self, status: &mut ProviderStatus) {
        status.balance = self.balance;
        status.details.extend(self.details);
    }
}

/// The account behind an API key. `Ok(None)`: a provider without a cheap account endpoint.
pub(super) async fn api_key_account(
    provider: &str,
    key: &str,
) -> Result<Option<ApiAccount>, String> {
    Ok(Some(match provider {
        "deepseek" => {
            let body = get_json("https://api.deepseek.com/user/balance", |request| {
                request.bearer_auth(key)
            })
            .await?;
            parse_deepseek(&body)
        }
        "orcarouter" => {
            let body = get_json("https://api.orcarouter.ai/v1/balance", |request| {
                request.bearer_auth(key)
            })
            .await?;
            parse_orcarouter(&body)
        }
        "openrouter" => {
            let body = get_json("https://openrouter.ai/api/v1/key", |request| {
                request.bearer_auth(key)
            })
            .await?;
            parse_openrouter(&body)
        }
        "openai" => {
            get_json("https://api.openai.com/v1/models", |request| {
                request.bearer_auth(key)
            })
            .await?;
            ApiAccount::default()
        }
        _ => return Ok(None),
    }))
}

fn number(value: Option<&Value>) -> Option<f64> {
    match value? {
        Value::Number(number) => number.as_f64(),
        Value::String(text) => text.parse().ok(),
        _ => None,
    }
}

fn parse_deepseek(body: &Value) -> ApiAccount {
    let infos = body
        .get("balance_infos")
        .and_then(Value::as_array)
        .map_or(&[][..], Vec::as_slice);
    let info = infos
        .iter()
        .find(|info| info.get("currency").and_then(Value::as_str) == Some("USD"))
        .or_else(|| infos.first());
    let mut account = ApiAccount::default();
    if let Some(info) = info {
        let currency = info
            .get("currency")
            .and_then(Value::as_str)
            .unwrap_or("USD");
        account.balance = number(info.get("total_balance")).map(|amount| Balance {
            amount,
            currency: currency.to_string(),
        });
        if let Some(granted) = number(info.get("granted_balance")).filter(|g| *g > 0.0) {
            account
                .details
                .push(detail("Granted", format!("{granted:.2}")));
        }
    }
    if body.get("is_available").and_then(Value::as_bool) == Some(false) {
        account
            .details
            .push(detail("API", "balance too low to call the API"));
    }
    account
}

fn parse_orcarouter(body: &Value) -> ApiAccount {
    let free: f64 = body
        .get("free_credit")
        .and_then(Value::as_array)
        .map_or(0.0, |credits| {
            credits
                .iter()
                .filter_map(|credit| number(credit.get("balance_usd")))
                .sum()
        });
    let paid = number(body.get("paid_balance"));
    let mut account = ApiAccount {
        balance: paid.map(|paid| Balance {
            amount: paid + free,
            currency: "USD".to_string(),
        }),
        details: Vec::new(),
    };
    if free > 0.0 {
        account
            .details
            .push(detail("Free credit", format!("{free:.2}")));
    }
    account
}

fn parse_openrouter(body: &Value) -> ApiAccount {
    let data = body.get("data").unwrap_or(body);
    let mut account = ApiAccount {
        balance: number(data.get("limit_remaining")).map(|amount| Balance {
            amount,
            currency: "USD".to_string(),
        }),
        details: Vec::new(),
    };
    if let Some(usage) = number(data.get("usage")) {
        account.details.push(detail("Spent", format!("{usage:.2}")));
    }
    if account.balance.is_none() {
        account.details.push(detail("Spend limit", "none"));
    }
    if data.get("is_free_tier").and_then(Value::as_bool) == Some(true) {
        account.details.push(detail("Tier", "free"));
    }
    account
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn anthropic_profile_reads_account_plan_and_tier() {
        let body = json!({
            "account": {"email": "a@b.c", "has_claude_max": true},
            "organization": {
                "organization_type": "claude_max", "rate_limit_tier": "default_claude_max_20x",
                "subscription_status": "active", "has_extra_usage_enabled": false,
                "plan_display_name": "Ultra"
            }
        });
        assert_eq!(
            parse_anthropic_profile(&body),
            AnthropicProfile {
                email: Some("a@b.c".to_string()),
                plan: Some("Ultra".to_string()),
                details: vec![
                    detail("Rate-limit tier", "default_claude_max_20x"),
                    detail("Subscription", "active"),
                    detail("Extra usage", "off"),
                ],
            }
        );
    }

    #[test]
    fn deepseek_balance_prefers_usd_and_parses_decimal_strings() {
        let body = json!({"is_available": true, "balance_infos": [
            {"currency": "CNY", "total_balance": "5.00", "granted_balance": "0.00", "topped_up_balance": "5.00"},
            {"currency": "USD", "total_balance": "0.88", "granted_balance": "0.00", "topped_up_balance": "0.88"},
        ]});
        assert_eq!(
            parse_deepseek(&body),
            ApiAccount {
                balance: Some(Balance {
                    amount: 0.88,
                    currency: "USD".to_string()
                }),
                details: vec![],
            }
        );
    }

    #[test]
    fn orcarouter_balance_adds_free_credit_to_paid() {
        let body = json!({"object": "balance", "workspace_id": 1, "unit": "USD", "paid_balance": 8.4454,
            "free_credit": [{"model": "orca/dub", "balance": 6, "unit": "USD", "balance_usd": 6}],
            "promo_credits": []});
        assert_eq!(
            parse_orcarouter(&body),
            ApiAccount {
                balance: Some(Balance {
                    amount: 14.4454,
                    currency: "USD".to_string()
                }),
                details: vec![detail("Free credit", "6.00")],
            }
        );
    }

    #[test]
    fn openrouter_key_reports_remaining_limit_or_spend_only() {
        let limited = json!({"data": {"label": "k", "usage": 3.5, "limit": 10.0, "limit_remaining": 6.5, "is_free_tier": false}});
        assert_eq!(
            parse_openrouter(&limited),
            ApiAccount {
                balance: Some(Balance {
                    amount: 6.5,
                    currency: "USD".to_string()
                }),
                details: vec![detail("Spent", "3.50")],
            }
        );
        let unlimited = json!({"data": {"usage": 1.25, "limit": null, "limit_remaining": null, "is_free_tier": true}});
        assert_eq!(
            parse_openrouter(&unlimited),
            ApiAccount {
                balance: None,
                details: vec![
                    detail("Spent", "1.25"),
                    detail("Spend limit", "none"),
                    detail("Tier", "free")
                ],
            }
        );
    }
}
