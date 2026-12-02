//! The Codex login's localhost callback server on the app
//! registration's redirect port. Only a matching redirect settles the
//! login. A bind failure is not an error: the dead server's wait
//! settles empty and the login continues on the manual paste.

use std::sync::Arc;

use super::callback_http::{
    error_page, query_param, read_request_head, success_page, write_response, SettleOnce,
};
use tokio::net::TcpListener;

pub(crate) const CALLBACK_HOST_ENV: &str = "BEEHIVE_OAUTH_CALLBACK_HOST";

/// The registered redirect port (the registration's, not a scan
/// range).
const CALLBACK_PORT: u16 = 1455;
const CALLBACK_PATH: &str = "/auth/callback";

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CallbackCode {
    pub code: String,
}

/// A running callback server; the `None` slot is the never-bound
/// server, whose wait settles empty immediately.
///
/// Dropping aborts the accept loop, releasing the port — a settled
/// or cancelled login never wedges the registered port.
pub struct CodexCallbackServer {
    shared: Option<Arc<SettleOnce<CallbackCode>>>,
    port: Option<u16>,
    task: Option<tokio::task::JoinHandle<()>>,
}

impl Drop for CodexCallbackServer {
    fn drop(&mut self) {
        if let Some(task) = self.task.take() {
            task.abort();
        }
    }
}

impl CodexCallbackServer {
    /// Bind the registered redirect port; a bind failure leaves the
    /// dead server.
    pub async fn start(state: &str) -> Self {
        let host = std::env::var(CALLBACK_HOST_ENV).unwrap_or_else(|_| "127.0.0.1".to_string());
        Self::bind(&host, CALLBACK_PORT, state)
            .await
            .unwrap_or_else(|_| CodexCallbackServer::dead())
    }

    /// Bind one exact host and port; the caller owns the failure.
    ///
    /// # Errors
    ///
    /// Returns an error when the listener cannot be bound.
    pub async fn bind(host: &str, port: u16, state: &str) -> Result<Self, String> {
        let listener = TcpListener::bind((host, port))
            .await
            .map_err(|error| format!("port {port}: {error}"))?;
        let bound_port = listener.local_addr().map_or(port, |addr| addr.port());
        let shared = Arc::new(SettleOnce::<CallbackCode>::default());
        let task_shared = Arc::clone(&shared);
        let state = state.to_string();
        let task = tokio::spawn(async move {
            loop {
                let Ok((stream, _)) = listener.accept().await else {
                    break;
                };
                let shared = Arc::clone(&task_shared);
                let state = state.clone();
                tokio::spawn(async move {
                    serve_callback(stream, &shared, &state).await;
                });
            }
        });
        Ok(CodexCallbackServer {
            shared: Some(shared),
            port: Some(bound_port),
            task: Some(task),
        })
    }

    /// The never-bound server: its wait settles empty (the manual
    /// paste is the remaining path).
    #[must_use]
    pub fn dead() -> Self {
        CodexCallbackServer {
            shared: None,
            port: None,
            task: None,
        }
    }

    /// The bound port (`None` on the dead server).
    #[must_use]
    pub fn port(&self) -> Option<u16> {
        self.port
    }

    /// The code, or `None` when the wait was cancelled.
    pub async fn wait_for_code(&self) -> Option<CallbackCode> {
        self.shared.as_ref()?.wait().await
    }

    /// Settle the waiter with `None`.
    pub async fn cancel(&self) {
        if let Some(shared) = &self.shared {
            shared.settle(None).await;
        }
    }
}

/// One browser request: read it, answer it, settle the login only on
/// a matching redirect.
async fn serve_callback(
    mut stream: tokio::net::TcpStream,
    shared: &SettleOnce<CallbackCode>,
    state: &str,
) {
    let Some(request) = read_request_head(&mut stream).await else {
        let _ = write_response(
            &mut stream,
            "400 Bad Request",
            error_page("Callback route not found.", None),
        )
        .await;
        return;
    };
    let target = request
        .lines()
        .next()
        .unwrap_or_default()
        .split_whitespace()
        .nth(1)
        .unwrap_or_default();
    let path = target.split('?').next().unwrap_or_default();
    if path != CALLBACK_PATH {
        let _ = write_response(
            &mut stream,
            "404 Not Found",
            error_page("Callback route not found.", None),
        )
        .await;
        return;
    }
    let query = target.split_once('?').map_or("", |(_, query)| query);
    let code = query_param(query, "code");
    if query_param(query, "state").as_deref() != Some(state) {
        let _ = write_response(
            &mut stream,
            "400 Bad Request",
            error_page("State mismatch.", None),
        )
        .await;
        return;
    }
    match code {
        Some(code) if !code.is_empty() => {
            shared.settle(Some(CallbackCode { code })).await;
            let _ = write_response(
                &mut stream,
                "200 OK",
                success_page("OpenAI authentication completed. You can close this window."),
            )
            .await;
        }
        _ => {
            let _ = write_response(
                &mut stream,
                "400 Bad Request",
                error_page("Missing authorization code.", None),
            )
            .await;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;
    use tokio::io::AsyncWriteExt as _;

    async fn live(state: &str) -> (CodexCallbackServer, u16) {
        let server = CodexCallbackServer::bind("127.0.0.1", 0, state)
            .await
            .expect("a free loopback port binds");
        let port = server.port().expect("a bound server carries its port");
        (server, port)
    }

    async fn request(port: u16, target: &str) -> String {
        use tokio::io::AsyncReadExt as _;
        let mut stream = tokio::net::TcpStream::connect(("127.0.0.1", port))
            .await
            .expect("the callback server accepts the connection");
        stream
            .write_all(format!("GET {target} HTTP/1.1\r\nHost: localhost\r\n\r\n").as_bytes())
            .await
            .expect("the request writes");
        let mut response = String::new();
        let mut buffer = [0u8; 4096];
        loop {
            let read = stream.read(&mut buffer).await.unwrap_or(0);
            if read == 0 {
                break;
            }
            response.push_str(&String::from_utf8_lossy(&buffer[..read]));
            if response.contains("</html>") {
                break;
            }
        }
        response
    }

    /// The fragmentation regression: a request split across reads
    /// stays complete.
    #[tokio::test]
    async fn a_request_split_across_reads_parses() {
        let (server, port) = live("the-state").await;
        let mut stream = tokio::net::TcpStream::connect(("127.0.0.1", port))
            .await
            .expect("the callback server accepts the connection");
        stream
            .write_all(b"GET /auth/call")
            .await
            .expect("the first fragment writes");
        stream.flush().await.expect("the fragment flushes");
        tokio::time::sleep(Duration::from_millis(20)).await;
        stream
            .write_all(b"back?code=split-code&state=the-state HTTP/1.1\r\nHost: localhost\r\n\r\n")
            .await
            .expect("the rest of the request writes");
        let code = tokio::time::timeout(Duration::from_secs(2), server.wait_for_code())
            .await
            .expect("the split request settles")
            .expect("the code settles");
        assert_eq!(code.code, "split-code");
    }

    #[tokio::test]
    async fn a_matching_redirect_settles_the_code() {
        let (server, port) = live("the-state").await;
        let response = request(port, "/auth/callback?code=the-code&state=the-state").await;
        assert!(response.starts_with("HTTP/1.1 200 OK"), "{response}");
        assert!(
            response.contains("OpenAI authentication completed. You can close this window."),
            "{response}"
        );
        assert_eq!(
            server.wait_for_code().await,
            Some(CallbackCode {
                code: "the-code".to_string()
            })
        );
    }

    #[tokio::test]
    async fn a_state_mismatch_answers_and_keeps_waiting() {
        let (server, port) = live("the-state").await;
        let response = request(port, "/auth/callback?code=c&state=other").await;
        assert!(
            response.starts_with("HTTP/1.1 400 Bad Request"),
            "{response}"
        );
        assert!(response.contains("State mismatch."), "{response}");
        // A mismatch never settles the login; cancellation does.
        server.cancel().await;
        assert_eq!(server.wait_for_code().await, None);
    }

    #[tokio::test]
    async fn a_missing_code_answers_and_keeps_waiting() {
        let (server, port) = live("the-state").await;
        let response = request(port, "/auth/callback?state=the-state").await;
        assert!(
            response.starts_with("HTTP/1.1 400 Bad Request"),
            "{response}"
        );
        assert!(
            response.contains("Missing authorization code."),
            "{response}"
        );
        server.cancel().await;
        assert_eq!(server.wait_for_code().await, None);
    }

    #[tokio::test]
    async fn an_unknown_route_answers_404_without_settling() {
        let (server, port) = live("the-state").await;
        let response = request(port, "/other?code=c&state=the-state").await;
        assert!(response.starts_with("HTTP/1.1 404 Not Found"), "{response}");
        assert!(response.contains("Callback route not found."), "{response}");
        server.cancel().await;
        assert_eq!(server.wait_for_code().await, None);
    }

    #[tokio::test]
    async fn the_dead_server_settles_empty_immediately() {
        let server = CodexCallbackServer::dead();
        assert_eq!(server.port(), None);
        assert_eq!(server.wait_for_code().await, None);
    }

    #[tokio::test]
    async fn an_unbindable_port_yields_the_error() {
        let held = std::net::TcpListener::bind(("127.0.0.1", 0)).expect("a probe port");
        let port = held.local_addr().unwrap().port();
        assert!(CodexCallbackServer::bind("127.0.0.1", port, "s")
            .await
            .is_err());
    }
}
