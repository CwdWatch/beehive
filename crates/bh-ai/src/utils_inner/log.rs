//! Minimal structured logger shared by bh-ai and its consumers: entries go to an injectable sink;
//! the library never writes files and logging must never throw into the caller.

use std::io::Write as _;
use std::sync::RwLock;

use serde::{Serialize, Serializer};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum LogLevel {
    Debug,
    Info,
    Warn,
    Error,
}

impl Serialize for LogLevel {
    fn serialize<S: Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(self.as_str())
    }
}

impl LogLevel {
    #[must_use]
    pub fn as_str(self) -> &'static str {
        match self {
            LogLevel::Debug => "debug",
            LogLevel::Info => "info",
            LogLevel::Warn => "warn",
            LogLevel::Error => "error",
        }
    }
}

#[derive(Debug, Clone, Serialize)]
pub struct LogEntry {
    pub ts: String,
    pub level: LogLevel,
    pub component: String,
    pub msg: String,
    #[serde(flatten)]
    pub fields: serde_json::Value,
}

pub type LogSink = std::sync::Arc<dyn Fn(&LogEntry) + Send + Sync>;

static SINK: RwLock<Option<LogSink>> = RwLock::new(None);

/// Install the process-wide log sink. Pass None to restore the default.
///
/// # Panics
///
/// Panics when the sink lock is poisoned.
pub fn set_log_sink(next: Option<LogSink>) {
    *SINK.write().unwrap() = next;
}

/// Install a sink writing each entry to stderr as one JSON line.
pub fn install_stderr_log_sink() {
    set_log_sink(Some(std::sync::Arc::new(|entry: &LogEntry| {
        if let Ok(line) = serde_json::to_string(entry) {
            let _ = writeln!(std::io::stderr().lock(), "{line}");
        }
    })));
}

fn emit(level: LogLevel, component: &str, msg: &str, fields: serde_json::Value) {
    let entry = LogEntry {
        ts: iso_timestamp(),
        level,
        component: component.to_string(),
        msg: msg.to_string(),
        fields,
    };
    let sink = SINK.read().unwrap().clone();
    if let Some(sink) = sink {
        sink(&entry);
    }
}

fn iso_timestamp() -> String {
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default();
    bh_types::civil_time::iso_from_unix_ms(
        i64::try_from(now.as_millis()).expect("milliseconds since the epoch fit i64"),
    )
}

#[derive(Clone)]
pub struct Logger {
    component: String,
}

impl Logger {
    pub fn debug(&self, msg: &str, fields: serde_json::Value) {
        emit(LogLevel::Debug, &self.component, msg, fields);
    }
    pub fn info(&self, msg: &str, fields: serde_json::Value) {
        emit(LogLevel::Info, &self.component, msg, fields);
    }
    pub fn warn(&self, msg: &str, fields: serde_json::Value) {
        emit(LogLevel::Warn, &self.component, msg, fields);
    }
    pub fn error(&self, msg: &str, fields: serde_json::Value) {
        emit(LogLevel::Error, &self.component, msg, fields);
    }
}

#[must_use]
pub fn get_logger(component: &str) -> Logger {
    Logger {
        component: component.to_string(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn timestamps_are_rfc3339() {
        let ts = iso_timestamp();
        assert_eq!(ts.len(), 24);
        assert!(ts.ends_with('Z'));
        assert_eq!(&ts[4..5], "-");
    }

    #[test]
    fn sink_receives_entries() {
        let received = std::sync::Arc::new(std::sync::Mutex::new(Vec::new()));
        let sink_handle = received.clone();
        set_log_sink(Some(std::sync::Arc::new(move |entry: &LogEntry| {
            sink_handle.lock().unwrap().push(entry.level);
        })));
        get_logger("test").error("boom", serde_json::json!({}));
        set_log_sink(None);
        assert_eq!(*received.lock().unwrap(), vec![LogLevel::Error]);
    }
}
