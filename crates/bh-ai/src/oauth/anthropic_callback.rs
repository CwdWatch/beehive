//! The Anthropic login's localhost callback server on the registered
//! redirect port. Only a matching redirect settles the login; error
//! responses, missing parameters, and unknown routes answer their
//! page and keep waiting. A bind failure is a hard error.

use std::net::ToSocketAddrs;
use std::sync::Arc;

use super::callback_http::{
    error_page, query_param, read_request_head, success_page, write_response, SettleOnce,
};

pub(crate) const CALLBACK_HOST_ENV: &str = "BEEHIVE_OAUTH_CALLBACK_HOST";

/// The registered redirect port (the registration's, not a scan
/// range).
pub(crate) const CALLBACK_PORT: u16 = 53_692;
pub(crate) const CALLBACK_PATH: &str = "/callback";
/// The exchange's `redirect_uri` in every path.
pub(crate) const REDIRECT_URI: &str = "http://localhost:53692/callback";

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CallbackCode {
    pub code: String,
    pub state: String,
}

/// A running callback server.
///
/// Dropping aborts the accept loop, releasing the port — a settled or cancelled
/// login never wedges the registered port.
#[derive(Debug)]
pub struct AnthropicCallbackServer {
    shared: Arc<SettleOnce<CallbackCode>>,
    #[cfg(test)]
    port: u16,
    task: Option<tokio::task::JoinHandle<()>>,
}

impl Drop for AnthropicCallbackServer {
    fn drop(&mut self) {
        if let Some(task) = self.task.take() {
            task.abort();
        }
    }
}

impl AnthropicCallbackServer {
    /// Bind the registered redirect port on the callback host; a bind failure is the login's hard
    /// error.
    ///
    /// # Errors
    ///
    /// Returns an error when the listener cannot be bound.
    pub fn start(state: &str) -> Result<Self, String> {
        let host = std::env::var(CALLBACK_HOST_ENV).unwrap_or_else(|_| "127.0.0.1".to_string());
        Self::bind(&host, CALLBACK_PORT, state)
    }

    /// Bind one exact host and port; the caller owns the failure.
    ///
    /// # Errors
    ///
    /// Returns an error when the listener cannot be bound.
    pub fn bind(host: &str, port: u16, state: &str) -> Result<Self, String> {
        // `SO_REUSEADDR`: lingering TIME_WAIT connections on the
        // registered port must not fail the next login's bind. Unix
        // only: on Windows the flag instead lets a second socket bind
        // over a live listener (the port-sharing hijack class), so the
        // plain bind keeps the accurate in-use failure.
        let addr: std::net::SocketAddr = (host, port)
            .to_socket_addrs()
            .map_err(|error| format!("port {port}: {error}"))?
            .next()
            .ok_or_else(|| format!("port {port}: no addresses"))?;
        let socket = if addr.is_ipv4() {
            tokio::net::TcpSocket::new_v4()
        } else {
            tokio::net::TcpSocket::new_v6()
        }
        .map_err(|error| format!("port {port}: {error}"))?;
        socket
            .set_reuseaddr(true)
            .map_err(|error| format!("port {port}: {error}"))?;
        socket
            .bind(addr)
            .map_err(|error| format!("port {port}: {error}"))?;
        let listener = socket
            .listen(1024)
            .map_err(|error| format!("port {port}: {error}"))?;
        #[cfg(test)]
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
        Ok(AnthropicCallbackServer {
            shared,
            #[cfg(test)]
            port: bound_port,
            task: Some(task),
        })
    }

    #[cfg(test)]
    pub fn port(&self) -> u16 {
        self.port
    }

    /// Settle the waiter with `None` (the tests drive the cancellation
    /// path).
    #[cfg(test)]
    pub async fn cancel(&self) {
        self.shared.settle(None).await;
    }

    /// The code and state, or `None` when the wait was cancelled.
    pub async fn wait_for_code(&self) -> Option<CallbackCode> {
        self.shared.wait().await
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
    // The OAuth error response is checked before the parameters: the
    // provider answered, the login did not complete.
    if let Some(error) = query_param(query, "error") {
        let _ = write_response(
            &mut stream,
            "400 Bad Request",
            error_page(
                "Anthropic authentication did not complete.",
                Some(&format!("Error: {error}")),
            ),
        )
        .await;
        return;
    }
    let (code, echoed) = match (query_param(query, "code"), query_param(query, "state")) {
        (Some(code), Some(echoed)) if !code.is_empty() => (code, echoed),
        _ => {
            let _ = write_response(
                &mut stream,
                "400 Bad Request",
                error_page("Missing code or state parameter.", None),
            )
            .await;
            return;
        }
    };
    if echoed != state {
        let _ = write_response(
            &mut stream,
            "400 Bad Request",
            error_page("State mismatch.", None),
        )
        .await;
        return;
    }
    shared
        .settle(Some(CallbackCode {
            code,
            state: echoed,
        }))
        .await;
    let _ = write_response(
        &mut stream,
        "200 OK",
        success_page("Anthropic authentication completed. You can close this window."),
    )
    .await;
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::AsyncWriteExt as _;

    fn live(state: &str) -> (AnthropicCallbackServer, u16) {
        let server = AnthropicCallbackServer::bind("127.0.0.1", 0, state)
            .expect("a free loopback port binds");
        let port = server.port();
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

    #[tokio::test]
    async fn a_matching_redirect_settles_the_code_and_state() {
        let (server, port) = live("the-state");
        let response = request(port, "/callback?code=the-code&state=the-state").await;
        assert!(response.starts_with("HTTP/1.1 200 OK"));
        assert!(response.contains("Anthropic authentication completed"));
        assert_eq!(
            server.wait_for_code().await,
            Some(CallbackCode {
                code: "the-code".to_string(),
                state: "the-state".to_string(),
            })
        );
    }

    #[tokio::test]
    async fn an_error_response_answers_its_page_and_keeps_waiting() {
        let (server, port) = live("the-state");
        let response = request(port, "/callback?error=access_denied").await;
        assert!(response.starts_with("HTTP/1.1 400 Bad Request"));
        assert!(response.contains("Anthropic authentication did not complete"));
        assert!(response.contains("Error: access_denied"));
        // A non-matching response never settles the login; the cancel
        // does.
        server.cancel().await;
        assert!(server.wait_for_code().await.is_none());
    }

    #[tokio::test]
    async fn missing_parameters_and_state_mismatch_never_settle() {
        let (server, port) = live("the-state");
        let missing = request(port, "/callback?code=the-code").await;
        assert!(missing.starts_with("HTTP/1.1 400 Bad Request"));
        assert!(missing.contains("Missing code or state parameter."));
        let mismatch = request(port, "/callback?code=the-code&state=other").await;
        assert!(mismatch.starts_with("HTTP/1.1 400 Bad Request"));
        assert!(mismatch.contains("State mismatch."));
        let unknown = request(port, "/other?code=the-code&state=the-state").await;
        assert!(unknown.starts_with("HTTP/1.1 404 Not Found"));
        assert!(unknown.contains("Callback route not found."));
        server.cancel().await;
        assert!(server.wait_for_code().await.is_none());
    }

    #[tokio::test]
    async fn a_bound_port_fails_the_start_clearly() {
        // The registered port is occupied, so the login fails (TS
        // rejects the server promise with the bind error). Skip when
        // the port was already busy before this test — the blocker
        // cannot stage the bind-failure path on a held port.
        let Ok(blocker) = std::net::TcpListener::bind(("127.0.0.1", CALLBACK_PORT)) else {
            return;
        };
        let error = AnthropicCallbackServer::start("the-state").unwrap_err();
        assert!(error.contains("port 53692"), "{error}");
        // The in-use failure is OS-phrased (EADDRINUSE on Unix,
        // WSAEADDRINUSE on Windows).
        assert!(error.contains("Address already in use"), "{error}");
        drop(blocker);
    }
}
