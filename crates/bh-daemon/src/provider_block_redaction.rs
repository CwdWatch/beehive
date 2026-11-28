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
        let Some(diagnostics) = row
            .pointer_mut("/message/diagnostics")
            .and_then(Value::as_array_mut)
        else {
            continue;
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
}
