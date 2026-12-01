//! `OpenAI` Responses compaction: `POST /responses/compact` (the public API) and its ChatGPT
//! backend twin (`/codex/responses/compact`). The reply is the new context window: the retained
//! items plus an opaque encrypted `compaction` item. It carries no readable summary.

use serde_json::{json, Value};

use crate::env_api_keys::get_env_api_key;
use crate::models::calculate_cost;
use crate::providers::openai_codex_responses::request::{
    build_sse_headers, extract_account_id, resolve_codex_url,
};
use crate::providers::openai_codex_responses::{build_request_body, OpenAICodexResponsesOptions};
use crate::providers::openai_responses::{build_headers, OpenAIResponsesOptions};
use crate::providers::openai_responses_shared::{
    convert_responses_messages, ConvertResponsesMessagesOptions, OPENAI_TOOL_CALL_PROVIDERS,
};
use crate::providers::remote_compaction::{post_json, RemoteCompactionOutput};
use crate::types::{Context, Model, StreamOptions, Usage};
use crate::utils_inner::stream_failure::ProviderError;

pub(crate) async fn compact_openai(
    model: &Model,
    context: &Context,
    options: &StreamOptions,
) -> Result<RemoteCompactionOutput, ProviderError> {
    let api_key = options
        .api_key
        .clone()
        .or_else(|| get_env_api_key(&model.provider))
        .unwrap_or_default();
    let input = convert_responses_messages(
        model,
        context,
        &OPENAI_TOOL_CALL_PROVIDERS,
        ConvertResponsesMessagesOptions {
            include_system_prompt: false,
        },
    );
    let mut body = json!({ "model": model.id, "input": input });
    if let Some(system_prompt) = &context.system_prompt {
        body["instructions"] = json!(system_prompt);
    }
    if let Some(session_id) = &options.session_id {
        body["prompt_cache_key"] = json!(session_id);
    }
    let responses_options = OpenAIResponsesOptions::from_base(options.clone());
    let mut headers = build_headers(
        model,
        &api_key,
        &responses_options,
        options.session_id.as_deref(),
    );
    headers.push(("content-type".into(), "application/json".into()));
    let url = format!("{}/responses/compact", model.base_url.trim_end_matches('/'));
    let (reply, request_id) = post_json(model, url, headers, body, options).await?;
    parse_compaction_reply(model, &reply, request_id)
}

pub(crate) async fn compact_codex(
    model: &Model,
    context: &Context,
    options: &StreamOptions,
) -> Result<RemoteCompactionOutput, ProviderError> {
    let token = options
        .api_key
        .clone()
        .filter(|key| !key.is_empty())
        .or_else(|| get_env_api_key(&model.provider))
        .ok_or_else(|| {
            ProviderError::Message(format!("No API key for provider: {}", model.provider))
        })?;
    let account_id = extract_account_id(&token).map_err(|message| {
        ProviderError::Message(format!("Failed to extract accountId from token: {message}"))
    })?;
    // The backend's compact endpoint takes the request body's context fields and no sampling or
    // streaming ones.
    let codex_options = OpenAICodexResponsesOptions::from_base(options.clone());
    let mut full = build_request_body(model, context, &codex_options);
    let full = full.as_object_mut().expect("request body is an object");
    let mut body = serde_json::Map::new();
    for key in [
        "model",
        "input",
        "instructions",
        "tools",
        "parallel_tool_calls",
        "reasoning",
        "text",
    ] {
        if let Some(value) = full.remove(key) {
            body.insert(key.into(), value);
        }
    }
    let mut headers = build_sse_headers(
        model.headers.as_ref(),
        options.headers.as_ref(),
        &account_id,
        &token,
        options.session_id.as_deref(),
    );
    headers.retain(|(name, _)| !name.eq_ignore_ascii_case("accept"));
    headers.push(("accept".into(), "application/json".into()));
    let url = format!("{}/compact", resolve_codex_url(&model.base_url));
    let (reply, request_id) = post_json(model, url, headers, Value::Object(body), options).await?;
    parse_compaction_reply(model, &reply, request_id)
}

fn parse_compaction_reply(
    model: &Model,
    reply: &Value,
    request_id: Option<String>,
) -> Result<RemoteCompactionOutput, ProviderError> {
    let items = reply
        .get("output")
        .and_then(Value::as_array)
        .filter(|items| {
            items
                .iter()
                .any(|item| item.get("type").and_then(Value::as_str) == Some("compaction"))
        })
        .ok_or_else(|| ProviderError::Message("OpenAI returned no compaction item".to_string()))?;
    let count = |field: &str| {
        reply
            .pointer(&format!("/usage/{field}"))
            .and_then(Value::as_u64)
            .unwrap_or(0)
    };
    let mut usage = Usage {
        input: count("input_tokens"),
        output: count("output_tokens"),
        ..Usage::default()
    };
    usage.total_tokens = crate::types::usage_total_tokens(&usage);
    calculate_cost(model, &mut usage, None);
    Ok(RemoteCompactionOutput {
        summary: None,
        payload: Value::Array(items.clone()),
        usage,
        request_id,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::types::{ModelInput, UserMessage, UserMessageContent};

    fn model(provider: &str, api: &str) -> Model {
        Model {
            id: "gpt-5.5".into(),
            name: "gpt".into(),
            api: api.into(),
            provider: provider.into(),
            base_url: "https://api.openai.com/v1".into(),
            reasoning: true,
            thinking_level_map: None,
            input: vec![ModelInput::Text],
            cost: crate::types::zero_model_cost(),
            context_window: 400_000,
            max_tokens: 128_000,
            max_tokens_explicit: false,
            featured: None,
            headers: None,
            compat: None,
        }
    }

    /// The documented `response.compaction` object: retained items plus the encrypted item.
    fn documented_reply() -> Value {
        json!({
            "id": "resp_001",
            "object": "response.compaction",
            "created_at": 1_764_967_971,
            "output": [
                { "id": "msg_000", "type": "message", "status": "completed", "role": "user",
                  "content": [{ "type": "input_text", "text": "Plan a trip to Kyoto." }] },
                { "id": "cmp_001", "type": "compaction", "encrypted_content": "gAAAA..." }
            ],
            "usage": { "input_tokens": 139, "output_tokens": 438, "total_tokens": 577 }
        })
    }

    #[test]
    fn the_compacted_window_is_the_payload_and_has_no_readable_summary() {
        let output = parse_compaction_reply(
            &model("openai", "openai-responses"),
            &documented_reply(),
            None,
        )
        .expect("documented reply parses");
        assert_eq!(output.summary, None);
        assert_eq!(output.payload, documented_reply()["output"]);
        assert_eq!((output.usage.input, output.usage.output), (139, 438));
    }

    #[test]
    fn a_reply_without_a_compaction_item_is_an_error() {
        let reply = json!({ "output": [{ "type": "message" }] });
        assert!(
            parse_compaction_reply(&model("openai", "openai-responses"), &reply, None).is_err()
        );
    }

    #[test]
    fn the_window_replays_in_place_of_the_summary_for_the_same_model() {
        let replay = bh_types::ai::RemoteCompactionReplay {
            remote: bh_types::session::RemoteCompaction {
                provider: "openai".into(),
                model: "gpt-5.5".into(),
                payload: documented_reply()["output"].clone(),
            },
            extra_text: None,
        };
        let mut rest = serde_json::Map::new();
        rest.insert(
            bh_types::ai::REMOTE_COMPACTION_KEY.into(),
            serde_json::to_value(&replay).unwrap(),
        );
        let context = Context {
            system_prompt: None,
            messages: vec![crate::types::Message::User(UserMessage {
                content: UserMessageContent::Text("text summary".into()),
                timestamp: 1,
                rest,
            })],
            tools: None,
        };
        let convert = |model: &Model| {
            convert_responses_messages(
                model,
                &context,
                &OPENAI_TOOL_CALL_PROVIDERS,
                ConvertResponsesMessagesOptions {
                    include_system_prompt: false,
                },
            )
        };
        let same = model("openai", "openai-responses");
        assert_eq!(
            convert(&same),
            documented_reply()["output"].as_array().unwrap().clone()
        );
        let mut other = same;
        other.id = "gpt-5.4".into();
        assert_eq!(
            convert(&other),
            vec![json!({
                "role": "user",
                "content": [{ "type": "input_text", "text": "text summary" }],
            })]
        );
    }
}
