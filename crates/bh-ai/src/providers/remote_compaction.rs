//! Provider-side (remote) compaction: which providers offer it, the shared request plumbing, and
//! the result type. Each provider's request building and reply parsing live beside its provider.

use serde_json::Value;

use crate::providers::anthropic::{compact_anthropic, API_ANTHROPIC_MESSAGES};
use crate::providers::openai_codex_responses::API_OPENAI_CODEX_RESPONSES;
use crate::providers::openai_responses::API_OPENAI_RESPONSES;
use crate::providers::openai_responses_compact::{compact_codex, compact_openai};
use crate::types::{Context, Model, StreamOptions, Usage};
use crate::utils_inner::http::{send, RequestOptions};
use crate::utils_inner::sse::SseDecoder;
use crate::utils_inner::stream_failure::ProviderError;

/// What a provider returned for a compaction request.
#[derive(Debug, Clone, PartialEq)]
pub struct RemoteCompactionOutput {
    /// The provider's readable summary, when it returns one. `None` means the compacted context is
    /// opaque and the caller still needs its own summary text.
    pub summary: Option<String>,
    /// The provider's compacted context, to be replayed to the same model.
    pub payload: Value,
    pub usage: Usage,
    pub request_id: Option<String>,
}

/// Whether `model`'s provider can compact a conversation on the server.
#[must_use]
pub fn supports_remote_compaction(model: &Model) -> bool {
    matches!(
        (model.provider.as_str(), model.api.as_str()),
        ("anthropic", API_ANTHROPIC_MESSAGES)
            | ("openai", API_OPENAI_RESPONSES)
            | ("openai-codex", API_OPENAI_CODEX_RESPONSES)
    )
}

/// Compact `context` on the provider's server. `instructions` replaces the provider's summarization
/// prompt where the provider takes one.
///
/// # Errors
///
/// Returns the provider's failure, or a message when the provider has no remote compaction or its
/// reply carries no compacted context.
pub async fn compact_remote(
    model: &Model,
    context: &Context,
    options: &StreamOptions,
    instructions: Option<&str>,
) -> Result<RemoteCompactionOutput, ProviderError> {
    match (model.provider.as_str(), model.api.as_str()) {
        ("anthropic", API_ANTHROPIC_MESSAGES) => {
            compact_anthropic(model, context, options, instructions).await
        }
        ("openai", API_OPENAI_RESPONSES) => compact_openai(model, context, options).await,
        ("openai-codex", API_OPENAI_CODEX_RESPONSES) => {
            compact_codex(model, context, options).await
        }
        _ => Err(ProviderError::Message(format!(
            "{} has no remote compaction",
            model.provider
        ))),
    }
}

/// POST `body` as JSON and return the parsed reply with the provider's request id.
pub(crate) async fn post_json(
    model: &Model,
    url: String,
    headers: Vec<(String, String)>,
    body: Value,
    options: &StreamOptions,
) -> Result<(Value, Option<String>), ProviderError> {
    let (text, request_id) = post(model, url, headers, body, options).await?;
    let reply = serde_json::from_str(&text).map_err(|error| {
        ProviderError::Message(format!("Invalid compaction reply JSON: {error}"))
    })?;
    Ok((reply, request_id))
}

/// POST `body` to a server-sent-events endpoint and return every JSON event of the reply with the
/// provider's request id.
pub(crate) async fn post_event_stream(
    model: &Model,
    url: String,
    headers: Vec<(String, String)>,
    body: Value,
    options: &StreamOptions,
) -> Result<(Vec<Value>, Option<String>), ProviderError> {
    let (text, request_id) = post(model, url, headers, body, options).await?;
    let mut decoder = SseDecoder::new();
    let mut events = decoder.push_text(&text);
    events.extend(decoder.finish());
    let events = events
        .iter()
        .filter(|event| !event.data.trim().is_empty() && event.data.trim() != "[DONE]")
        .filter_map(|event| serde_json::from_str(&event.data).ok())
        .collect();
    Ok((events, request_id))
}

async fn post(
    model: &Model,
    url: String,
    headers: Vec<(String, String)>,
    body: Value,
    options: &StreamOptions,
) -> Result<(String, Option<String>), ProviderError> {
    let body = match &options.on_payload {
        Some(on_payload) => on_payload(body.clone(), model).unwrap_or(body),
        None => body,
    };
    let mut response = send(RequestOptions {
        method: reqwest::Method::POST,
        url,
        headers,
        body: Some(body.to_string()),
        signal: options.signal.clone(),
        timeout_ms: options.timeout_ms,
        connection: crate::utils_inner::stream_failure::ConnectionErrorProfile::Sdk,
        transport: crate::utils_inner::http::Transport::Http1,
    })
    .await?;
    let request_id = response
        .headers
        .get("request-id")
        .or_else(|| response.headers.get("x-request-id"))
        .cloned();
    let text = response.read_all_text().await?;
    if response.status >= 400 {
        return Err(ProviderError::from_http_status_body(
            response.status,
            &text,
            response.headers.clone(),
        ));
    }
    Ok((text, request_id))
}
