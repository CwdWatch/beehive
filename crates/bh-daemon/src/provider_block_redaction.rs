//! Agents read transcripts (their own through `rlm.session.messages`, a family member's through
//! `agent_observe`). A provider block's details are for the user only: the agent-facing reads drop
//! them, keeping just the kind.

use serde_json::Value;

/// Remove the user-only provider-block details from a `get_session_messages` reply.
pub(crate) fn redact_provider_block_details(reply: &mut Value) {
    let Some(rows) = reply.get_mut("messages").and_then(Value::as_array_mut) else {
        return;
    };
    for row in rows {
        redact_message(row.get_mut("message"));
    }
}

/// The same redaction for a `get_session_context` reply, whose `context.messages` are bare messages.
pub(crate) fn redact_context_provider_block_details(reply: &mut Value) {
    let Some(messages) = reply
        .pointer_mut("/context/messages")
        .and_then(Value::as_array_mut)
    else {
        return;
    };
    for message in messages {
        redact_message(Some(message));
    }
}

fn redact_message(message: Option<&mut Value>) {
    let Some(diagnostics) = message
        .and_then(|message| message.get_mut("diagnostics"))
        .and_then(Value::as_array_mut)
    else {
        return;
    };
    for diagnostic in diagnostics {
        let blocked = matches!(
            diagnostic.pointer("/details/kind").and_then(Value::as_str),
            Some("refusal" | "safety")
        );
        if !blocked {
            continue;
        }
        if let Some(fields) = diagnostic.as_object_mut() {
            fields.remove("error");
        }
        if let Some(details) = diagnostic.get_mut("details").and_then(Value::as_object_mut) {
            details.retain(|key, _| key == "kind");
        }
    }
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    #[test]
    fn agents_see_only_the_kind_of_a_provider_block() {
        let mut reply = json!({ "messages": [{ "index": 0, "message": { "role": "assistant", "diagnostics": [
            { "type": "provider_stream_failure", "error": { "message": "flagged" },
              "details": { "kind": "safety", "message": "flagged", "raw": "{...}", "blockedText": "partial" } },
            { "type": "provider_stream_failure", "error": { "message": "overloaded" }, "details": { "kind": "overloaded", "raw": "x" } },
        ] } }] });
        super::redact_provider_block_details(&mut reply);
        assert_eq!(
            reply["messages"][0]["message"]["diagnostics"],
            json!([
                { "type": "provider_stream_failure", "details": { "kind": "safety" } },
                { "type": "provider_stream_failure", "error": { "message": "overloaded" }, "details": { "kind": "overloaded", "raw": "x" } },
            ])
        );
    }

    #[test]
    fn a_context_read_drops_provider_block_details_too() {
        let mut reply = json!({ "context": { "messages": [{ "role": "assistant", "diagnostics": [
            { "type": "provider_stream_failure", "error": { "message": "flagged" },
              "details": { "kind": "safety", "raw": "{...}" } },
        ] }] } });
        super::redact_context_provider_block_details(&mut reply);
        assert_eq!(
            reply["context"]["messages"][0]["diagnostics"],
            json!([{ "type": "provider_stream_failure", "details": { "kind": "safety" } }])
        );
    }
}
