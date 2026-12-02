//! The `@on_model_request` plugin hook: before every model request the session's plugin host
//! may add text to the request's tail context. The text is never saved to the transcript.

use std::sync::{Arc, RwLock};

use bh_agent::stream::StreamFn;
use bh_agent::types::Message;
use serde_json::json;

use crate::plugins::{ModelFacts, SessionPlugins};

/// Estimated tokens of the context a request sends: the newest measured assistant usage plus a
/// chars/4 estimate of the messages after it.
fn context_tokens(messages: &[Message]) -> u64 {
    let anchor = messages.iter().rposition(|message| {
        matches!(message, Message::Assistant(assistant) if assistant.usage.total_tokens > 0)
    });
    let (measured, trailing) = match anchor {
        Some(index) => match &messages[index] {
            Message::Assistant(assistant) => (assistant.usage.total_tokens, &messages[index + 1..]),
            Message::User(_) | Message::ToolResult(_) => (0, messages),
        },
        None => (0, messages),
    };
    measured
        + trailing
            .iter()
            .map(|message| {
                serde_json::to_string(message)
                    .map_or(0, |json| json.len() as u64)
                    .div_ceil(4)
            })
            .sum::<u64>()
}

/// Wrap `stream` so each request first asks the plugins' `model_request` handlers for notes.
pub(super) fn plugin_notes_on_request(
    stream: StreamFn,
    plugins: Arc<SessionPlugins>,
    tool_output: Arc<RwLock<super::ToolOutputStats>>,
) -> StreamFn {
    Arc::new(move |model, mut context, options| {
        let stream = Arc::clone(&stream);
        let plugins = Arc::clone(&plugins);
        let tool_output = Arc::clone(&tool_output);
        Box::pin(async move {
            let facts = json!({
                "context_tokens": context_tokens(&context.messages),
                "tool_output_tokens": tool_output
                    .read()
                    .unwrap_or_else(std::sync::PoisonError::into_inner)
                    .tokens,
            });
            let facts_model = ModelFacts {
                provider: &model.provider,
                id: &model.id,
                context_window: model.context_window,
                max_tokens: model.max_tokens,
            };
            let notes: Vec<String> = plugins
                .run("model_request", facts_model, facts)
                .await
                .into_iter()
                .filter_map(|note| {
                    note.as_str()
                        .filter(|note| !note.is_empty())
                        .map(str::to_owned)
                })
                .collect();
            if !notes.is_empty() {
                let notes = notes.join("\n\n");
                context.tail_context = Some(match context.tail_context.take() {
                    Some(tail) => format!("{tail}\n\n{notes}"),
                    None => notes,
                });
            }
            stream(model, context, options).await
        })
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    use bh_agent::stream::{LlmContext, StreamRequestOptions};

    fn captured_tail(dir: &std::path::Path, tool_output_tokens: u64) -> Option<String> {
        let (python, env) = crate::plugins::test_python();
        let host = crate::plugins::PluginHost::with_python(python, vec![dir.to_path_buf()], env);
        let sent = Arc::new(std::sync::Mutex::new(None));
        let stream: StreamFn = {
            let sent = Arc::clone(&sent);
            Arc::new(move |_, context, _| {
                *sent.lock().unwrap() = Some(context.tail_context);
                Box::pin(async { anyhow::bail!("captured request") })
            })
        };
        let session = crate::plugins::RouteSession {
            active_id: String::new(),
            session_id: "s".into(),
            cwd: "/".into(),
            name: None,
            depth: 0,
            is_subagent: false,
        };
        let stats = Arc::new(RwLock::new(super::super::ToolOutputStats {
            tokens: tool_output_tokens,
            ..Default::default()
        }));
        let plugins = Arc::new(SessionPlugins::new(host, session));
        let wrapped = plugin_notes_on_request(stream, plugins, stats);
        let model = crate::plugins::test_model();
        let model = serde_json::from_value(serde_json::to_value(model).unwrap()).unwrap();
        let context = LlmContext {
            tail_context: Some("scratchpad".into()),
            ..Default::default()
        };
        let runtime = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap();
        let _ = runtime.block_on(wrapped(model, context, StreamRequestOptions::default()));
        let tail = sent
            .lock()
            .unwrap()
            .take()
            .expect("request reached the provider");
        tail
    }

    /// A plugin's text reaches the request tail context after the existing tail, plugin texts
    /// join in file order, the facts are the session's, and no plugin means no note.
    #[test]
    fn plugin_text_reaches_the_request_tail_and_no_plugin_adds_nothing() {
        let dir = tempfile::tempdir().unwrap();
        assert_eq!(captured_tail(dir.path(), 7), Some("scratchpad".into()));
        std::fs::write(
            dir.path().join("a.py"),
            "from beehive_plugin import on_model_request\n@on_model_request\ndef a(ctx):\n    return f'a {ctx.tool_output_tokens} {ctx.model.context_window}'\n@on_model_request\ndef quiet(ctx):\n    return None\n",
        )
        .unwrap();
        std::fs::write(
            dir.path().join("b.py"),
            "from beehive_plugin import on_model_request\n@on_model_request\ndef b(ctx):\n    return 'b'\n",
        )
        .unwrap();
        std::fs::write(
            dir.path().join("c.py"),
            "from beehive_plugin import on_model_request\n@on_model_request\ndef c(ctx):\n    raise KeyError('nope')\n",
        )
        .unwrap();
        assert_eq!(
            captured_tail(dir.path(), 7),
            Some("scratchpad\n\na 7 1000\n\nb".into())
        );
    }
}
