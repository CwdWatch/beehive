//! The provider-side path end to end against a local server: the compaction row carries the
//! provider's block, and the next request replays it for the same model only.
use super::*;
use tokio::io::{AsyncReadExt, AsyncWriteExt};

/// Serve one canned JSON reply and return the request it received.
async fn serve_once(reply: serde_json::Value) -> (String, tokio::task::JoinHandle<String>) {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base_url = format!("http://{}", listener.local_addr().unwrap());
    let served = tokio::spawn(async move {
        let (mut socket, _) = listener.accept().await.unwrap();
        let mut request = Vec::new();
        let mut chunk = [0u8; 8192];
        loop {
            let read = socket.read(&mut chunk).await.unwrap();
            request.extend_from_slice(&chunk[..read]);
            let text = String::from_utf8_lossy(&request).into_owned();
            let Some((head, body)) = text.split_once("\r\n\r\n") else {
                continue;
            };
            let length = head
                .lines()
                .find_map(|line| {
                    line.to_ascii_lowercase()
                        .strip_prefix("content-length: ")?
                        .parse::<usize>()
                        .ok()
                })
                .unwrap_or(0);
            if body.len() >= length {
                break;
            }
        }
        let body = reply.to_string();
        let response = format!(
            "HTTP/1.1 200 OK\r\ncontent-type: application/json\r\ncontent-length: {}\r\nconnection: close\r\n\r\n{body}",
            body.len()
        );
        socket.write_all(response.as_bytes()).await.unwrap();
        String::from_utf8(request).unwrap()
    });
    (base_url, served)
}

fn anthropic_model(base_url: &str, id: &str) -> bh_types::ai::Model {
    let mut model = faux_registration().get_model();
    model.id = id.to_string();
    model.api = "anthropic-messages".to_string();
    model.provider = "anthropic".to_string();
    model.base_url = base_url.to_string();
    model.context_window = 200_000;
    model.max_tokens = 64_000;
    model
}

#[tokio::test]
async fn remote_compaction_persists_the_block_and_replays_it_to_the_same_model_only() {
    let block = serde_json::json!({
        "type": "compaction",
        "content": "## Goal\nthe provider's summary",
        "signature": "EuYBCkQY",
    });
    let (base_url, served) = serve_once(serde_json::json!({
        "id": "msg_1",
        "type": "message",
        "role": "assistant",
        "content": [block],
        "stop_reason": "compaction",
        "usage": {
            "input_tokens": 0,
            "output_tokens": 0,
            "iterations": [{ "type": "compaction", "input_tokens": 144, "output_tokens": 276 }],
        },
    }))
    .await;
    let model = anthropic_model(&base_url, "claude-opus-4-6");
    let tmp = tempfile::tempdir().unwrap();
    let mut session = session_with_turns(tmp.path(), 3);
    let outcome = execute_compaction(
        &mut session,
        CompactOptions {
            model: model.clone(),
            api_key: Some("sk-ant-api-test".to_string()),
            custom_instructions: None,
            settings: super::super::compaction::CompactionSettings {
                keep_recent_tokens: 20,
                ..Default::default()
            },
            abort: None,
            harness_digest: None,
            auxiliary: None,
            semantic_edges: None,
            remote: Some(RemoteCompactionInputs {
                system_prompt: "system".to_string(),
                tools: Vec::new(),
            }),
            summary_delta: None,
        },
    )
    .await
    .unwrap();
    let CompactOutcome::Ran(run) = outcome else {
        panic!("expected the compaction to run");
    };

    let request = served.await.unwrap().to_ascii_lowercase();
    assert!(
        request.contains("anthropic-beta: compact-2026-09-04"),
        "{request}"
    );
    assert!(
        request.contains(r#""compaction":{"type":"summarize""#),
        "{request}"
    );
    assert_eq!(run.entry.summary, "## Goal\nthe provider's summary");
    assert_eq!(
        run.entry.remote,
        Some(bh_types::session::RemoteCompaction {
            provider: "anthropic".to_string(),
            model: "claude-opus-4-6".to_string(),
            payload: block.clone(),
        })
    );

    let llm = super::super::messages::convert_to_llm(&rebuilt_context_after_compaction(&session));
    let AgentMessage::User(summary) = &llm[0] else {
        panic!("expected the summary user message, got {:?}", llm[0]);
    };
    assert_eq!(
        summary
            .remote_compaction_for("anthropic", "claude-opus-4-6")
            .map(|replay| replay.remote.payload),
        Some(block)
    );
    assert!(summary
        .remote_compaction_for("anthropic", "claude-sonnet-4-6")
        .is_none());
    assert!(summary.content.text().contains("the provider's summary"));
}
