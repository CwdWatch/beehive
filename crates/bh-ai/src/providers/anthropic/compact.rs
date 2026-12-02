//! Anthropic on-demand compaction: one `compaction` request that returns a signed summary block,
//! and the check that later requests carry such a block (which needs the beta header).

use serde_json::{json, Value};

use crate::env_api_keys::get_env_api_key;
use crate::models::calculate_cost;
use crate::providers::anthropic::params::build_params;
use crate::providers::anthropic::{build_request_headers, get_cache_control, AnthropicOptions};
use crate::providers::remote_compaction::{post_json, RemoteCompactionOutput};
use crate::types::{Context, Message, Model, StreamOptions, Usage};
use crate::utils_inner::stream_failure::ProviderError;

/// Whether `context` replays a compaction block that `model` produced.
pub(crate) fn replays_remote_compaction(model: &Model, context: &Context) -> bool {
    context.messages.iter().any(|message| match message {
        Message::User(user) => user
            .remote_compaction_for(&model.provider, &model.id)
            .is_some(),
        Message::Assistant(_) | Message::ToolResult(_) => false,
    })
}

/// Ask the API to summarize every message of `context`; the reply is one `compaction` block.
pub(crate) async fn compact_anthropic(
    model: &Model,
    context: &Context,
    options: &StreamOptions,
    instructions: Option<&str>,
) -> Result<RemoteCompactionOutput, ProviderError> {
    let api_key = options
        .api_key
        .clone()
        .or_else(|| get_env_api_key(&model.provider))
        .unwrap_or_default();
    let (headers, is_oauth) = build_request_headers(
        model,
        &api_key,
        false,
        false,
        true,
        options.headers.as_ref(),
        options.session_id.as_deref(),
    );
    let (_, cache_control) = get_cache_control(model, options.cache_retention);
    let anthropic_options = AnthropicOptions {
        base: options.clone(),
        thinking_enabled: Some(false),
        ..Default::default()
    };
    let mut params = build_params(
        model,
        context,
        is_oauth,
        Some(&anthropic_options),
        cache_control.as_ref(),
    );
    let body = params
        .as_object_mut()
        .expect("request params are an object");
    // A compaction request is a plain call that never streams and takes none of the reply controls.
    body.remove("stream");
    body.remove("tool_choice");
    let mut compaction = json!({ "type": "summarize" });
    if let Some(instructions) = instructions {
        compaction["instructions"] = json!(instructions);
    }
    body.insert("compaction".into(), compaction);

    let url = format!("{}/v1/messages", model.base_url.trim_end_matches('/'));
    let (reply, request_id) = post_json(model, url, headers, params, options).await?;
    parse_compaction_reply(model, &reply, request_id)
}

fn parse_compaction_reply(
    model: &Model,
    reply: &Value,
    request_id: Option<String>,
) -> Result<RemoteCompactionOutput, ProviderError> {
    let stop_reason = reply.get("stop_reason").and_then(Value::as_str);
    let block = reply
        .get("content")
        .and_then(Value::as_array)
        .and_then(|blocks| {
            blocks
                .iter()
                .find(|block| block.get("type").and_then(Value::as_str) == Some("compaction"))
        });
    let (Some(block), Some("compaction")) = (block, stop_reason) else {
        return Err(ProviderError::Message(format!(
            "Anthropic returned no compaction block (stop_reason: {})",
            stop_reason.unwrap_or("none")
        )));
    };
    let summary = block
        .get("content")
        .and_then(Value::as_str)
        .filter(|summary| !summary.trim().is_empty())
        .map(str::to_string);

    // The top-level counts are zero: the summarization call is reported in `usage.iterations`.
    let mut usage = Usage::default();
    for iteration in reply
        .pointer("/usage/iterations")
        .and_then(Value::as_array)
        .into_iter()
        .flatten()
    {
        let count = |field: &str| iteration.get(field).and_then(Value::as_u64).unwrap_or(0);
        usage.input += count("input_tokens");
        usage.output += count("output_tokens");
        usage.cache_read += count("cache_read_input_tokens");
        usage.cache_write += count("cache_creation_input_tokens");
    }
    usage.total_tokens = crate::types::usage_total_tokens(&usage);
    calculate_cost(model, &mut usage, None);
    Ok(RemoteCompactionOutput {
        summary,
        payload: block.clone(),
        usage,
        request_id,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::types::{ModelInput, UserMessage, UserMessageContent};

    fn model() -> Model {
        Model {
            id: "claude-opus-4-6".into(),
            name: "Opus".into(),
            api: "anthropic-messages".into(),
            provider: "anthropic".into(),
            base_url: "https://api.anthropic.com".into(),
            reasoning: true,
            thinking_level_map: None,
            input: vec![ModelInput::Text],
            cost: crate::types::zero_model_cost(),
            context_window: 200_000,
            max_tokens: 64_000,
            max_tokens_explicit: false,
            featured: None,
            headers: None,
            compat: None,
        }
    }

    /// The documented on-demand response: one `compaction` block, `stop_reason: "compaction"`, and
    /// the call's usage under `usage.iterations`.
    fn documented_reply() -> Value {
        json!({
            "id": "msg_013Zva2CMHLNnXjNJJKqJ2EF",
            "type": "message",
            "role": "assistant",
            "model": "claude-opus-4-6",
            "content": [{
                "type": "compaction",
                "content": "Summary of the conversation: the user is designing a recipe app.",
                "signature": "EuYBCkQY..."
            }],
            "stop_reason": "compaction",
            "usage": {
                "input_tokens": 0,
                "output_tokens": 0,
                "iterations": [{ "type": "compaction", "input_tokens": 144, "output_tokens": 276 }]
            }
        })
    }

    #[test]
    fn parses_the_documented_compaction_reply() {
        let output = parse_compaction_reply(&model(), &documented_reply(), Some("req_1".into()))
            .expect("documented reply parses");
        let usage = Usage {
            input: 144,
            output: 276,
            total_tokens: 420,
            ..Usage::default()
        };
        assert_eq!(
            output,
            RemoteCompactionOutput {
                summary: Some(
                    "Summary of the conversation: the user is designing a recipe app.".into()
                ),
                payload: documented_reply()["content"][0].clone(),
                usage,
                request_id: Some("req_1".into()),
            }
        );
    }

    #[test]
    fn a_reply_without_a_block_is_an_error() {
        let reply = json!({ "content": [], "stop_reason": "max_tokens" });
        let error = parse_compaction_reply(&model(), &reply, None).expect_err("no block");
        assert_eq!(
            error.to_string(),
            "Anthropic returned no compaction block (stop_reason: max_tokens)"
        );
    }

    #[test]
    fn replay_goes_first_as_an_assistant_block_for_the_same_model_only() {
        let replay = bh_types::ai::RemoteCompactionReplay {
            remote: bh_types::session::RemoteCompaction {
                provider: "anthropic".into(),
                model: "claude-opus-4-6".into(),
                payload: documented_reply()["content"][0].clone(),
            },
            extra_text: Some("digest".into()),
        };
        let mut rest = serde_json::Map::new();
        rest.insert(
            bh_types::ai::REMOTE_COMPACTION_KEY.into(),
            serde_json::to_value(&replay).unwrap(),
        );
        let context = Context {
            system_prompt: None,
            messages: vec![
                Message::User(UserMessage {
                    content: UserMessageContent::Text("text summary".into()),
                    timestamp: 1,
                    rest,
                }),
                Message::User(UserMessage {
                    content: UserMessageContent::Text("next question".into()),
                    timestamp: 2,
                    rest: serde_json::Map::default(),
                }),
            ],
            tools: None,
        };
        let same = super::super::convert::convert_messages(&context, &model(), false, None);
        assert_eq!(
            same,
            vec![
                json!({ "role": "assistant", "content": [documented_reply()["content"][0].clone()] }),
                json!({ "role": "user", "content": "digest" }),
                json!({ "role": "user", "content": "next question" }),
            ]
        );
        assert!(replays_remote_compaction(&model(), &context));

        let mut other = model();
        other.id = "claude-sonnet-4-6".into();
        let fallback = super::super::convert::convert_messages(&context, &other, false, None);
        assert_eq!(
            fallback,
            vec![
                json!({ "role": "user", "content": "text summary" }),
                json!({ "role": "user", "content": "next question" }),
            ]
        );
        assert!(!replays_remote_compaction(&other, &context));
    }
}
