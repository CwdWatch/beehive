//! The id + timestamp mint: the session id minters, the session file path, and the ISO-8601
//! timestamps.

use super::{HashMap, Path, PathBuf};

pub(super) fn generate_id(existing: &HashMap<String, usize>) -> String {
    for _ in 0..100 {
        let id = uuid::Uuid::new_v4().simple().to_string()[..8].to_string();
        if !existing.contains_key(&id) {
            return id;
        }
    }
    uuid::Uuid::new_v4().to_string()
}

pub(super) fn create_session_id() -> String {
    create_uuid_v7()
}

/// `UUIDv7` (timestamp-ordered, like the TS `createSessionId`).
fn create_uuid_v7() -> String {
    uuid::Uuid::now_v7().to_string()
}

#[must_use]
pub fn get_session_file_path(session_dir: &Path, session_id: &str) -> PathBuf {
    session_dir.join(format!("{session_id}.jsonl"))
}

#[must_use]
pub fn format_iso_now() -> String {
    // ISO-8601 with millisecond precision, like `new Date().toISOString()`.
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default();
    let millis = now.as_millis();
    format_iso(millis as i64)
}

#[must_use]
pub fn format_iso(millis: i64) -> String {
    bh_types::civil_time::iso_from_unix_ms(millis)
}
