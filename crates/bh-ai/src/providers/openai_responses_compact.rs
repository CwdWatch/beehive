//! `OpenAI` Responses compaction by explicit trigger: the ordinary streaming `/responses` request
//! with `{"type": "compaction_trigger"}` as its last input item (the public API and the `ChatGPT`
//! backend share it). The reply is an opaque encrypted `compaction` output item that replaces
//! the context it was computed from; it carries no readable summary.

use serde_json::{json, Value};

use crate::env_api_keys::get_env_api_key;
use crate::models::calculate_cost;
use crate::providers::openai_codex_responses::request::{
    build_sse_headers, extract_account_id, resolve_codex_url,
};
use crate::providers::openai_codex_responses::{build_request_body, OpenAICodexResponsesOptions};
use crate::providers::openai_responses::{build_headers, build_params, OpenAIResponsesOptions};
use crate::providers::remote_compaction::{post_event_stream, RemoteCompactionOutput};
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
    let responses_options = OpenAIResponsesOptions::from_base(options.clone());
    let mut body = build_params(model, context, &responses_options);
    append_compaction_trigger(&mut body);
    let headers = build_headers(
        model,
        &api_key,
        &responses_options,
        options.session_id.as_deref(),
    );
    let url = format!("{}/responses", model.base_url.trim_end_matches('/'));
    let (events, request_id) = post_event_stream(model, url, headers, body, options).await?;
    parse_compaction_events(model, &events, request_id)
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
    let mut body = build_request_body(
        model,
        context,
        &OpenAICodexResponsesOptions::from_base(options.clone()),
    );
    append_compaction_trigger(&mut body);
    let headers = build_sse_headers(
        model.headers.as_ref(),
        options.headers.as_ref(),
        &account_id,
        &token,
        options.session_id.as_deref(),
    );
    let url = resolve_codex_url(&model.base_url);
    let (events, request_id) = post_event_stream(model, url, headers, body, options).await?;
    parse_compaction_events(model, &events, request_id)
}

fn append_compaction_trigger(body: &mut Value) {
    if let Some(input) = body.get_mut("input").and_then(Value::as_array_mut) {
        input.push(json!({ "type": "compaction_trigger" }));
    }
}

/// The reply's `compaction` output item and the completed response's usage.
fn parse_compaction_events(
    model: &Model,
    events: &[Value],
    request_id: Option<String>,
) -> Result<RemoteCompactionOutput, ProviderError> {
    let item = events
        .iter()
        .filter(|event| {
            event.get("type").and_then(Value::as_str) == Some("response.output_item.done")
        })
        .filter_map(|event| event.get("item"))
        .find(|item| item.get("type").and_then(Value::as_str) == Some("compaction"))
        .ok_or_else(|| ProviderError::Message("OpenAI returned no compaction item".to_string()))?;
    let reported = events
        .iter()
        .filter_map(|event| event.pointer("/response/usage"))
        .next_back();
    let count = |field: &str| {
        reported
            .and_then(|usage| usage.get(field))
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
        payload: json!([item]),
        usage,
        request_id,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::providers::openai_responses_shared::{
        convert_responses_messages, ConvertResponsesMessagesOptions, OPENAI_TOOL_CALL_PROVIDERS,
    };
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

    fn compaction_item() -> Value {
        json!({ "id": "cmp_001", "type": "compaction", "encrypted_content": "gAAAA..." })
    }

    /// The stream of a `compaction_trigger` request: the encrypted item, then the completed response.
    fn documented_events() -> Vec<Value> {
        vec![
            json!({ "type": "response.created", "response": { "id": "resp_001" } }),
            json!({ "type": "response.output_item.done", "output_index": 0, "item": compaction_item() }),
            json!({ "type": "response.completed", "response": {
                "id": "resp_001",
                "output": [compaction_item()],
                "usage": { "input_tokens": 139, "output_tokens": 438, "total_tokens": 577 }
            } }),
        ]
    }

    #[test]
    fn the_compaction_item_is_the_payload_and_has_no_readable_summary() {
        let model = model("openai", "openai-responses");
        let output = parse_compaction_events(&model, &documented_events(), Some("req_1".into()))
            .expect("documented stream parses");
        assert_eq!(output.summary, None);
        assert_eq!(output.payload, json!([compaction_item()]));
        assert_eq!((output.usage.input, output.usage.output), (139, 438));
    }

    #[test]
    fn a_stream_without_a_compaction_item_is_an_error() {
        let events = vec![json!({ "type": "response.completed", "response": { "output": [] } })];
        assert!(
            parse_compaction_events(&model("openai", "openai-responses"), &events, None).is_err()
        );
    }

    #[test]
    fn the_trigger_is_the_last_input_item() {
        let mut body = json!({ "input": [{ "role": "user", "content": "hi" }] });
        append_compaction_trigger(&mut body);
        assert_eq!(
            body["input"],
            json!([{ "role": "user", "content": "hi" }, { "type": "compaction_trigger" }])
        );
    }

    #[test]
    fn the_item_replays_in_place_of_the_summary_for_the_same_model() {
        let replay = bh_types::ai::RemoteCompactionReplay {
            remote: bh_types::session::RemoteCompaction {
                provider: "openai".into(),
                model: "gpt-5.5".into(),
                payload: json!([compaction_item()]),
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
        assert_eq!(convert(&same), vec![compaction_item()]);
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
