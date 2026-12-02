//! The shared login-UI shapes of the subscription OAuth flows. The
//! TUI renders the inline auth panel behind them, tests script the
//! answers; the flows stay surface-agnostic.

use std::future::Future;
use std::pin::Pin;
use std::time::Duration;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct OAuthPrompt {
    pub message: String,
    pub placeholder: Option<String>,
    pub allow_empty: bool,
}

/// The interactive surface one login drives: the auth URL block, the prompts, the progress lines,
/// and the manual paste racing a local callback server. `None` answers cancel the login.
pub trait OAuthLoginUi: Send + Sync {
    fn on_auth(&self, url: &str, instructions: Option<&str>);
    /// One prompt; `None` cancels the login.
    fn on_prompt(
        &self,
        prompt: &OAuthPrompt,
    ) -> Pin<Box<dyn Future<Output = Option<String>> + Send + '_>>;
    /// Fire-and-forget narration.
    fn on_progress(&self, message: &str);
    /// The paste racing the browser callback; resolving `None` cancels
    /// the login.
    fn on_manual_code_input(
        &self,
    ) -> Option<Pin<Box<dyn Future<Output = Option<String>> + Send + '_>>>;
    /// `true` once the pane that mounted the login exited: the flow
    /// checks it between poll steps and before network steps.
    fn is_cancelled(&self) -> bool {
        false
    }
}

/// Wall-clock epoch milliseconds in the credentials' `i64` convention.
pub(super) fn now_ms() -> i64 {
    i64::try_from(crate::utils_inner::diagnostics::now_ms()).unwrap_or(i64::MAX)
}

/// The error every flow returns when the user cancels the login.
pub const LOGIN_CANCELLED: &str = "Login cancelled";

/// How often a waiting flow re-checks [`OAuthLoginUi::is_cancelled`].
pub(super) const CANCEL_POLL_INTERVAL: Duration = Duration::from_millis(250);

/// The cooperative cancel flag ends the wait mid-sleep.
pub(super) async fn cancel_aware_sleep(
    ui: &dyn OAuthLoginUi,
    total: Duration,
) -> Result<(), String> {
    let deadline = tokio::time::Instant::now() + total;
    loop {
        if ui.is_cancelled() {
            return Err(LOGIN_CANCELLED.to_string());
        }
        let remaining = deadline.saturating_duration_since(tokio::time::Instant::now());
        if remaining.is_zero() {
            return Ok(());
        }
        tokio::time::sleep(remaining.min(CANCEL_POLL_INTERVAL)).await;
    }
}
