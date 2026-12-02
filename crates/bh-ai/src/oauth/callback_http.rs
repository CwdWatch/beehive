//! HTTP plumbing shared by the localhost OAuth callback servers: request-head reading, query
//! parsing, the outcome pages, and the settle-once slot a login waits on.

use tokio::io::{AsyncReadExt, AsyncWriteExt};

/// Settled once per login; the first settle wins.
// Two states: outer None = unsettled, inner None = settled-empty (cancelled).
#[allow(clippy::option_option)]
#[derive(Debug)]
pub(super) struct SettleOnce<T> {
    result: tokio::sync::Mutex<Option<Option<T>>>,
    notify: tokio::sync::Notify,
}

impl<T> Default for SettleOnce<T> {
    fn default() -> Self {
        Self {
            result: tokio::sync::Mutex::new(None),
            notify: tokio::sync::Notify::new(),
        }
    }
}

impl<T> SettleOnce<T> {
    pub(super) async fn settle(&self, result: Option<T>) {
        let mut slot = self.result.lock().await;
        if slot.is_none() {
            *slot = Some(result);
            drop(slot);
            // `notify_one` stores a permit when no waiter is registered yet, so a wait that checked
            // the empty slot just before the settle still wakes on its first poll —
            // `notify_waiters` would miss that window and hang the wait forever.
            self.notify.notify_one();
        }
    }

    /// The settled value, or `None` when the wait was cancelled.
    pub(super) async fn wait(&self) -> Option<T> {
        loop {
            if let Some(result) = self.result.lock().await.take() {
                return result;
            }
            self.notify.notified().await;
        }
    }
}

/// Read one request head, accumulating until the closing blank line
/// (a request split across reads stays complete).
pub(super) async fn read_request_head(stream: &mut tokio::net::TcpStream) -> Option<String> {
    let mut head = Vec::with_capacity(1024);
    let mut buffer = [0u8; 8192];
    loop {
        if head.windows(4).any(|window| window == b"\r\n\r\n") {
            return Some(String::from_utf8_lossy(&head).to_string());
        }
        if head.len() >= buffer.len() {
            // An oversized head: parse what arrived; the route checks
            // reject it.
            return Some(String::from_utf8_lossy(&head).to_string());
        }
        let read = stream.read(&mut buffer).await.ok()?;
        if read == 0 {
            return None;
        }
        head.extend_from_slice(&buffer[..read]);
    }
}

pub(super) async fn write_response(
    stream: &mut tokio::net::TcpStream,
    status: &str,
    body: String,
) -> std::io::Result<()> {
    let head = format!(
        "HTTP/1.1 {status}\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
        body.len()
    );
    stream.write_all(head.as_bytes()).await?;
    stream.write_all(body.as_bytes()).await?;
    stream.flush().await
}

/// One decoded query parameter (`+` as space, percent-decoded).
pub(super) fn query_param(query: &str, name: &str) -> Option<String> {
    for pair in query.split('&') {
        if pair.is_empty() {
            continue;
        }
        let (key, value) = pair.split_once('=').unwrap_or((pair, ""));
        if percent_decode(&key.replace('+', " ")) == name {
            return Some(percent_decode(&value.replace('+', " ")));
        }
    }
    None
}

fn percent_decode(value: &str) -> String {
    let bytes = value.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut index = 0;
    while index < bytes.len() {
        if bytes[index] == b'%' && index + 2 < bytes.len() {
            // The two bytes after `%` are decoded as bytes — a string slice there could split a
            // multi-byte character, so malformed escapes fall through to the literal byte.
            if let Ok(hex) = std::str::from_utf8(&bytes[index + 1..index + 3]) {
                if let Ok(byte) = u8::from_str_radix(hex, 16) {
                    out.push(byte);
                    index += 3;
                    continue;
                }
            }
        }
        out.push(bytes[index]);
        index += 1;
    }
    String::from_utf8_lossy(&out).to_string()
}

fn escape_html(value: &str) -> String {
    let mut out = String::with_capacity(value.len());
    for character in value.chars() {
        match character {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&quot;"),
            '\'' => out.push_str("&#39;"),
            other => out.push(other),
        }
    }
    out
}

/// A dark minimal page carrying the login outcome, with optional monospace details.
fn render_page(title: &str, message: &str, details: Option<&str>) -> String {
    let details_html = details.map_or_default(|details| {
        format!(
            r#"    <div class="details">{}</div>
"#,
            escape_html(details)
        )
    });
    format!(
        r#"<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{}</title>
  <style>
    body {{ margin: 0; min-height: 100vh; display: flex; align-items: center;
           justify-content: center; padding: 24px; background: #000; color: #fff;
           font-family: ui-sans-serif, system-ui, sans-serif; text-align: center; }}
    main {{ width: 100%; max-width: 560px; }}
    h1 {{ margin: 0 0 10px; font-size: 28px; line-height: 1.15; font-weight: 650; }}
    p {{ margin: 0; line-height: 1.7; color: #a1a1aa; font-size: 15px; }}
    .details {{ margin-top: 16px; font-family: ui-monospace, monospace; font-size: 13px;
                color: #a1a1aa; white-space: pre-wrap; word-break: break-word; }}
  </style>
</head>
<body>
  <main>
    <h1>Authentication</h1>
    <p>{}</p>
{}
  </main>
</body>
</html>"#,
        escape_html(title),
        escape_html(message),
        details_html
    )
}

pub(super) fn success_page(message: &str) -> String {
    render_page("Beehive authentication completed", message, None)
}

pub(super) fn error_page(message: &str, details: Option<&str>) -> String {
    render_page("Beehive authentication failed", message, details)
}

#[cfg(test)]
mod tests {
    use std::time::Duration;

    use super::*;

    /// The missed-notification regression: a settle landing between the wait's empty-slot check and
    /// its `notified` registration still wakes (the `notify_one` permit). A `notify_waiters` settle
    /// would hang here.
    #[tokio::test]
    async fn a_settle_in_the_registration_window_still_wakes() {
        let slot = SettleOnce::<String>::default();
        // The race window staged exactly: the slot check ran (empty), the `notified` future exists
        // but has not registered, and the settle lands in that window.
        let notified = slot.notify.notified();
        assert!(slot.result.lock().await.is_none(), "the slot starts empty");
        slot.settle(None).await;
        tokio::time::timeout(Duration::from_secs(2), notified)
            .await
            .expect("the wait wakes on the stored permit");
        assert_eq!(slot.result.lock().await.take(), Some(None));
    }

    #[test]
    fn query_and_percent_decoding() {
        assert_eq!(percent_decode("a%20b"), "a b");
        assert_eq!(percent_decode("bad%2"), "bad%2");
        // A `%` escape that would split a multi-byte character decodes as the literal bytes.
        assert_eq!(percent_decode("%9\u{e9}"), "%9\u{e9}");
        assert_eq!(
            query_param("code=1&state=2", "state"),
            Some("2".to_string())
        );
        assert_eq!(query_param("code=a+b", "code"), Some("a b".to_string()));
        assert_eq!(query_param("code", "state"), None);
        // A bare key carries an empty value, like `URLSearchParams`.
        assert_eq!(query_param("code&state=2", "code"), Some(String::new()));
    }

    #[test]
    fn the_pages_escape_their_text() {
        let page = error_page("<script>&\"'</script>", Some("<b>"));
        // The payload renders fully entity-encoded, never as raw markup.
        assert!(
            page.contains("&lt;script&gt;&amp;&quot;&#39;&lt;/script&gt;"),
            "{page}"
        );
        assert!(
            !page.contains("<script>") && !page.contains("<b>"),
            "{page}"
        );
    }
}
