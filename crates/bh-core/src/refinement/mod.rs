//! Continual harness state: entries, refinement events, persistence,
//! merge, history, and prompt rendering.

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

use anyhow::Context;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

/// Refinement entry kinds (the continual harness component set).
pub const REFINEMENT_KINDS: [&str; 5] = ["prompt", "memory", "skill", "subagent", "factory"];

/// Directory name under the agent dir (or session artifact dir).
pub const HARNESS_STATE_DIR_NAME: &str = "harness";
pub const REFINEMENT_HISTORY_FILE_NAME: &str = "refinement_history.jsonl";

/// Default overview limits (TS `DEFAULT_OVERVIEW_*` constants).
pub const DEFAULT_OVERVIEW_ENTRY_LIMIT: usize = 3;
pub const DEFAULT_OVERVIEW_REFINEMENT_LIMIT: usize = 10;
pub const DEFAULT_OVERVIEW_CONTENT_LIMIT: usize = 140;

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RefinementKind {
    Prompt,
    Memory,
    Skill,
    Subagent,
    Factory,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum RefinementAction {
    Create,
    Update,
    Delete,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum HarnessScope {
    Local,
    Global,
}

/// One editable continual harness entry. The TS schema keeps
/// `created_at`/`updated_at` snake-cased (the rest of the fields are
/// single words).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct HarnessEntry {
    pub id: String,
    pub kind: RefinementKind,
    pub title: String,
    pub content: String,
    pub path: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub scope: Option<HarnessScope>,
    pub reference: serde_json::Map<String, serde_json::Value>,
    #[serde(rename = "arguments")]
    pub arguments: serde_json::Map<String, serde_json::Value>,
    pub metadata: serde_json::Map<String, serde_json::Value>,
    pub source: String,
    #[serde(rename = "created_at")]
    pub created_at: String,
    #[serde(rename = "updated_at")]
    pub updated_at: String,
    pub version: u64,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct HarnessRefinementEvent {
    pub id: String,
    pub trigger: String,
    pub changes: Vec<String>,
    pub evidence: String,
    pub outcome: String,
    /// The TS event schema keeps the snake-cased `created_at`.
    #[serde(rename = "created_at")]
    pub created_at: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct HarnessState {
    pub schema: u64,
    /// Entries keyed by kind, then id. Ordered (`BTreeMap`): the state
    /// serializes to the on-disk harness JSON, and unordered iteration
    /// would write random key order (and churn the file between runs).
    pub entries: BTreeMap<RefinementKind, BTreeMap<String, HarnessEntry>>,
    pub refinements: Vec<HarnessRefinementEvent>,
}

#[must_use]
pub fn empty_harness_state() -> HarnessState {
    HarnessState {
        schema: 1,
        entries: [
            (RefinementKind::Prompt, BTreeMap::new()),
            (RefinementKind::Memory, BTreeMap::new()),
            (RefinementKind::Skill, BTreeMap::new()),
            (RefinementKind::Subagent, BTreeMap::new()),
            (RefinementKind::Factory, BTreeMap::new()),
        ]
        .into_iter()
        .collect(),
        refinements: Vec::new(),
    }
}

fn kind_from_name(name: &str) -> RefinementKind {
    match name {
        "prompt" => RefinementKind::Prompt,
        "memory" => RefinementKind::Memory,
        "skill" => RefinementKind::Skill,
        "factory" => RefinementKind::Factory,
        _ => RefinementKind::Subagent,
    }
}

#[must_use]
pub fn get_global_harness_state_dir(agent_dir: &Path) -> PathBuf {
    agent_dir.join(HARNESS_STATE_DIR_NAME)
}

#[must_use]
pub fn get_local_harness_state_dir(session_artifact_dir: Option<&Path>) -> Option<PathBuf> {
    session_artifact_dir.map(|dir| dir.join(HARNESS_STATE_DIR_NAME))
}

#[must_use]
pub fn get_harness_state_path(harness_state_dir: &Path) -> PathBuf {
    harness_state_dir.join("harness_state.json")
}

/// The file a harness-state writer must lock and write: the state file
/// resolved through file symlinks. The kernel resolves the same way for
/// both halves (`harness.py`'s `_locked` locks `realpath(state).lock`,
/// its save replaces the real file and leaves aliases in place), so a
/// file symlink at `harness_state.json` names the real file behind it —
/// locking or renaming the alias would miss the kernel's lock entirely
/// and replace the link itself. Every other spelling stays as given: a
/// missing or regular file, or a symlinked parent directory (the OS
/// resolves those on `mkdir` and rename).
pub(crate) fn resolved_state_file(state_path: &Path) -> PathBuf {
    let mut current = state_path.to_path_buf();
    // Follow a chain of file links the way `realpath` does; the bound
    // mirrors the OS's own ELOOP guard against cyclic links.
    for _ in 0..40 {
        let Ok(target) = std::fs::read_link(&current) else {
            return current;
        };
        current = if target.is_absolute() {
            target
        } else {
            current
                .parent()
                .unwrap_or_else(|| Path::new("."))
                .join(target)
        };
    }
    current
}

/// The settings file the factory opt-in gate reads: the agent dir's
/// settings.json, the same document the kernel-side gate resolves through
/// `BEEHIVE_CODING_AGENT_DIR` (the host exports the session's agent
/// dir to the kernel, so both sides read one setting).
pub const FACTORY_SETTINGS_FILE_NAME: &str = "settings.json";

/// The one refusal every gated factory surface raises while the opt-in is
/// off. Byte-identical to the kernel's `FACTORY_DISABLED_MESSAGE`
/// (`beehive-runtime/src/rlm/factory_engine/`), so one exact message pins
/// both sides of the gate.
pub const FACTORY_DISABLED_MESSAGE: &str = "the factory is disabled; enable it in /settings";

/// The `factory.enabled` opt-in setting (default off), read leniently from
/// the agent dir's settings.json exactly like the kernel-side
/// `rlm.factory.factory_enabled()`: a missing file or key, a wrong-typed
/// value, or a corrupt document all read as the fail-closed disabled
/// default, so an unreadable setting refuses the factory instead of
/// silently enabling it.
#[must_use]
pub fn factory_enabled(agent_dir: &Path) -> bool {
    let Ok(raw) = std::fs::read_to_string(agent_dir.join(FACTORY_SETTINGS_FILE_NAME)) else {
        return false;
    };
    let Ok(document) = serde_json::from_str::<serde_json::Value>(&raw) else {
        return false;
    };
    document
        .get("factory")
        .and_then(|factory| factory.get("enabled"))
        .and_then(serde_json::Value::as_bool)
        .unwrap_or(false)
}

/// Load harness state; a corrupt or unreadable file degrades to empty rather
/// than throwing (prompt builds run on every turn).
///
/// # Panics
///
/// The `get_mut(kind).unwrap()` cannot panic: the empty state pre-populates every kind map.
pub fn load_harness_state(harness_state_dir: &Path, scope: HarnessScope) -> HarnessState {
    let state_path = get_harness_state_path(harness_state_dir);
    let Ok(raw) = std::fs::read_to_string(&state_path) else {
        return empty_harness_state();
    };
    let Ok(parsed) = serde_json::from_str::<serde_json::Value>(&raw) else {
        return empty_harness_state();
    };
    let Some(parsed_obj) = parsed.as_object() else {
        return empty_harness_state();
    };
    let mut state = empty_harness_state();
    state.schema = parsed_obj
        .get("schema")
        .and_then(serde_json::Value::as_u64)
        .unwrap_or(1);
    for kind in REFINEMENT_KINDS {
        let kind_key = kind_from_name(kind);
        if let Some(records) = parsed_obj
            .get("entries")
            .and_then(|entries| entries.get(kind))
            .and_then(|records| records.as_object())
        {
            for (id, raw_entry) in records {
                let Ok(mut entry) = serde_json::from_value::<HarnessEntry>(raw_entry.clone())
                else {
                    continue;
                };
                entry.scope = Some(entry.scope.unwrap_or(scope));
                state
                    .entries
                    .get_mut(&kind_key)
                    .unwrap()
                    .insert(id.clone(), entry);
            }
        }
    }
    if let Some(refinements) = parsed_obj
        .get("refinements")
        .and_then(|value| value.as_array())
    {
        state.refinements = refinements
            .iter()
            .filter_map(|event| serde_json::from_value(event.clone()).ok())
            .collect();
    }
    state
}

fn read_harness_document(path: &Path) -> anyhow::Result<Option<Map<String, Value>>> {
    let raw = match std::fs::read(path) {
        Ok(raw) => raw,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(error) => {
            return Err(error)
                .with_context(|| format!("cannot read harness state at {}", path.display()));
        }
    };
    let document: Map<String, Value> = serde_json::from_slice(&raw)
        .with_context(|| format!("malformed harness state at {}", path.display()))?;
    anyhow::ensure!(
        document.get("schema").is_none_or(serde_json::Value::is_u64)
            && document
                .get("refinements")
                .is_none_or(serde_json::Value::is_array),
        "malformed harness state at {}: invalid schema or refinements",
        path.display()
    );
    Ok(Some(document))
}

fn harness_entries_object<'a>(
    document: &'a mut Map<String, Value>,
    path: &Path,
) -> anyhow::Result<&'a mut Map<String, Value>> {
    document
        .get_mut("entries")
        .and_then(Value::as_object_mut)
        .with_context(|| {
            format!(
                "malformed harness state at {}: expected an entries object",
                path.display()
            )
        })
}

/// Read raw entries for the browser, labeling each row by the store it came from.
/// Unknown fields are left intact and an absent state file is an empty store.
///
/// # Errors
/// Returns an error if the store cannot be read or its entries are malformed.
pub fn read_harness_entries(
    harness_state_dir: &Path,
    scope: HarnessScope,
) -> anyhow::Result<Vec<Value>> {
    let path = get_harness_state_path(harness_state_dir);
    let Some(mut document) = read_harness_document(&path)? else {
        return Ok(Vec::new());
    };
    let scope = match scope {
        HarnessScope::Local => "local",
        HarnessScope::Global => "global",
    };
    let entries = harness_entries_object(&mut document, &path)?;
    let mut rows = Vec::new();
    for kind in REFINEMENT_KINDS {
        let Some(records) = entries.remove(kind) else {
            continue;
        };
        let Value::Object(records) = records else {
            anyhow::bail!(
                "malformed harness state at {}: expected an object for {kind} entries",
                path.display()
            );
        };
        for (id, mut entry) in records {
            anyhow::ensure!(
                entry.get("kind").and_then(Value::as_str) == Some(kind)
                    && entry.get("id").and_then(Value::as_str) == Some(id.as_str())
                    && entry.get("title").is_some_and(Value::is_string)
                    && entry.get("content").is_some_and(Value::is_string),
                "malformed harness state at {}: invalid {kind} entry {id}",
                path.display()
            );
            entry["scope"] = Value::String(scope.into());
            rows.push(entry);
        }
    }
    Ok(rows)
}

/// Stable memory record exposed to a workflow and accepted back for replacement.
/// Identity and version are concurrency guards; only title, content, and path are editable.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct WorkflowMemory {
    pub scope: HarnessScope,
    pub id: String,
    pub version: u64,
    pub title: String,
    pub content: String,
    pub path: String,
}

/// Read every memory in one harness store using the strict browser reader.
///
/// # Errors
/// Returns an error when the state document or a memory row is malformed.
pub fn read_workflow_memories(
    harness_state_dir: &Path,
    scope: HarnessScope,
) -> anyhow::Result<Vec<WorkflowMemory>> {
    read_harness_entries(harness_state_dir, scope)?
        .into_iter()
        .filter(|entry| entry.get("kind").and_then(Value::as_str) == Some("memory"))
        .map(|entry| {
            let entry: HarnessEntry =
                serde_json::from_value(entry).context("invalid workflow memory snapshot")?;
            Ok(WorkflowMemory {
                scope,
                id: entry.id,
                version: entry.version,
                title: entry.title,
                content: entry.content,
                path: entry.path,
            })
        })
        .collect()
}

/// Replace every memory in one selected store, preserving all other harness data.
/// The returned backup is the exact pre-rewrite state file.
///
/// # Errors
/// Rejects missing, added, duplicated, stale, or cross-scope records before writing.
///
/// # Panics
/// Only if a record validated moments earlier vanishes from the locked document.
pub fn apply_workflow_memories(
    harness_state_dir: &Path,
    scope: HarnessScope,
    output: &Value,
) -> anyhow::Result<Option<PathBuf>> {
    let rewrites: Vec<WorkflowMemory> = serde_json::from_value(output.clone())
        .context("workflow memory output must be an array of memory records")?;
    let path = resolved_state_file(&get_harness_state_path(harness_state_dir));
    let lock = match lock_harness_state_file(&path) {
        Ok(lock) => lock,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound && rewrites.is_empty() => {
            return Ok(None);
        }
        Err(error) => {
            return Err(error)
                .with_context(|| format!("cannot lock harness state at {}", path.display()));
        }
    };
    let mut document = read_harness_document(&path)?
        .with_context(|| format!("harness state disappeared at {}", path.display()))?;
    let records = harness_entries_object(&mut document, &path)?
        .get_mut("memory")
        .context("malformed harness state: missing memory entries")?
        .as_object_mut()
        .context("malformed harness state: memory entries must be an object")?;
    anyhow::ensure!(
        rewrites.len() == records.len(),
        "workflow memory output must contain every selected memory exactly once"
    );
    let expected_scope = match scope {
        HarnessScope::Local => "local",
        HarnessScope::Global => "global",
    };
    let mut seen = std::collections::BTreeSet::new();
    for rewrite in &rewrites {
        anyhow::ensure!(
            rewrite.scope == scope && seen.insert(rewrite.id.as_str()),
            "workflow memory output contains a duplicate or wrong-scope record"
        );
        anyhow::ensure!(
            !rewrite.title.trim().is_empty()
                && !rewrite.content.trim().is_empty()
                && !rewrite.path.trim().is_empty(),
            "workflow memory title, content, and path cannot be blank"
        );
        let current = records
            .get(&rewrite.id)
            .and_then(Value::as_object)
            .with_context(|| format!("workflow memory {:?} no longer exists", rewrite.id))?;
        anyhow::ensure!(
            current.get("version").and_then(Value::as_u64) == Some(rewrite.version)
                && current.get("id").and_then(Value::as_str) == Some(rewrite.id.as_str())
                && current.get("kind").and_then(Value::as_str) == Some("memory")
                && current
                    .get("scope")
                    .and_then(Value::as_str)
                    .is_none_or(|value| value == expected_scope),
            "workflow memory {:?} changed while the workflow was running",
            rewrite.id
        );
    }
    if rewrites.is_empty() {
        return Ok(None);
    }
    let stamp = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_nanos();
    let backup = path.with_file_name(format!(
        "harness_state.pre-workflow-{stamp}-{}.json",
        std::process::id()
    ));
    std::fs::copy(&path, &backup)
        .with_context(|| format!("cannot back up harness state to {}", backup.display()))?;
    for rewrite in rewrites {
        let current = records
            .get_mut(&rewrite.id)
            .and_then(Value::as_object_mut)
            .expect("validated workflow memory remains present");
        current.insert("title".into(), Value::String(rewrite.title));
        current.insert("content".into(), Value::String(rewrite.content));
        current.insert("path".into(), Value::String(rewrite.path));
        current.insert(
            "version".into(),
            Value::from(rewrite.version.saturating_add(1)),
        );
    }
    lock.ensure_owned()?;
    write_harness_state_file(&path, &document)?;
    Ok(Some(backup))
}

/// Merge global + local states: local ids conflict-prefixed with their scope.
///
/// # Panics
///
/// The `get_mut(kind).unwrap()` cannot panic: the empty state pre-populates every kind map.
#[must_use]
pub fn merge_harness_states(
    global_state: &HarnessState,
    local_state: Option<&HarnessState>,
) -> HarnessState {
    let mut merged = empty_harness_state();
    merged.schema = global_state
        .schema
        .max(local_state.map_or(1, |state| state.schema));
    for kind in REFINEMENT_KINDS {
        let kind_key = kind_from_name(kind);
        let global_entries = &global_state.entries[&kind_key];
        for (id, entry) in global_entries {
            let mut scoped = entry.clone();
            scoped.scope = Some(HarnessScope::Global);
            merged
                .entries
                .get_mut(&kind_key)
                .unwrap()
                .insert(id.clone(), scoped);
        }
        if let Some(local_entries) = local_state.map(|state| &state.entries[&kind_key]) {
            for (id, entry) in local_entries {
                let mut scoped = entry.clone();
                scoped.scope = Some(HarnessScope::Local);
                let merged_id = if merged.entries[&kind_key].contains_key(id) {
                    format!("local:{id}")
                } else {
                    id.clone()
                };
                merged
                    .entries
                    .get_mut(&kind_key)
                    .unwrap()
                    .insert(merged_id, scoped);
            }
        }
    }
    merged.refinements.clone_from(&global_state.refinements);
    if let Some(local_state) = local_state {
        merged.refinements.extend(local_state.refinements.clone());
    }
    merged
}

/// Atomically save harness state (0o600 for new files).
///
/// # Errors
///
/// Error when the directory cannot be created, serialization fails, or the atomic write fails.
pub fn save_harness_state(
    harness_state_dir: &Path,
    state: &HarnessState,
) -> anyhow::Result<PathBuf> {
    std::fs::create_dir_all(harness_state_dir)?;
    // Replace the real file behind a state symlink, never the alias: the
    // link survives and both writers keep naming one file.
    let state_path = resolved_state_file(&get_harness_state_path(harness_state_dir));
    write_harness_state_file(&state_path, state)?;
    Ok(state_path)
}

fn write_harness_state_file(state_path: &Path, state: &impl Serialize) -> anyhow::Result<()> {
    let mut content = serde_json::to_string_pretty(state)?;
    content.push('\n');
    crate::settings::storage::atomic_write_with(
        state_path,
        &content,
        crate::settings::storage::AtomicWriteOptions { fsync: true },
    )
}

fn lock_harness_state_file(
    state_path: &Path,
) -> std::io::Result<crate::platform::lock_dir::LockDir> {
    crate::platform::lock_dir::LockDir::acquire_owned_retrying(
        state_path,
        std::time::Duration::from_secs(10),
        50,
        std::time::Duration::from_millis(20),
    )
}

/// Delete the row returned by [`read_harness_entries`] from its original store.
/// Only that entry is removed; source files and refinement history are untouched.
///
/// # Errors
/// Returns an error for a missing or changed row, a malformed document, or failed persistence.
pub fn delete_harness_entry_from_store(
    harness_state_dir: &Path,
    snapshot: &Value,
) -> anyhow::Result<()> {
    let snapshot = snapshot
        .as_object()
        .context("invalid harness entry snapshot")?;
    let kind = snapshot
        .get("kind")
        .and_then(Value::as_str)
        .filter(|kind| REFINEMENT_KINDS.contains(kind))
        .context("invalid harness entry kind")?;
    let id = snapshot
        .get("id")
        .and_then(Value::as_str)
        .context("invalid harness entry ID")?;
    let stale = || format!("harness entry {kind}:{id} changed or was removed; reopen /harness");

    let path = resolved_state_file(&get_harness_state_path(harness_state_dir));
    let lock = match lock_harness_state_file(&path) {
        Ok(lock) => lock,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => {
            return Err(error).with_context(stale);
        }
        Err(error) => {
            return Err(error)
                .with_context(|| format!("cannot lock harness state at {}", path.display()));
        }
    };
    let mut document = read_harness_document(&path)?.with_context(stale)?;
    let records = harness_entries_object(&mut document, &path)?
        .get_mut(kind)
        .with_context(stale)?
        .as_object_mut()
        .with_context(|| {
            format!(
                "malformed harness state at {}: expected an object for {kind} entries",
                path.display()
            )
        })?;
    let current = records
        .get(id)
        .with_context(stale)?
        .as_object()
        .with_context(|| {
            format!(
                "malformed harness state at {}: invalid {kind} entry {id}",
                path.display()
            )
        })?;
    // Scope is assigned by the store, not by the persisted entry. Compare every
    // other field, including unknown fields, without changing the loaded document.
    anyhow::ensure!(
        current
            .iter()
            .all(|(key, value)| key == "scope" || snapshot.get(key) == Some(value))
            && snapshot
                .keys()
                .all(|key| key == "scope" || current.contains_key(key)),
        "{}",
        stale()
    );
    records.remove(id);
    lock.ensure_owned()?;
    write_harness_state_file(&path, &document)
}

/// Locked read-modify-write of the harness state file: both writer sides
/// (the kernel and refine) take `{file}.lock` around the reload and the save.
///
/// # Errors
///
/// Error when the directory cannot be created, the state lock cannot be acquired, or the atomic write fails.
pub fn update_harness_state<R>(
    harness_state_dir: &Path,
    scope: HarnessScope,
    update: impl FnOnce(&mut HarnessState) -> R,
) -> anyhow::Result<(R, PathBuf)> {
    try_update_harness_state(harness_state_dir, scope, |state| Ok(update(state)))
}

/// A rejected update must exit before saving, including an apply-time setting gate.
pub(crate) fn try_update_harness_state<R>(
    harness_state_dir: &Path,
    scope: HarnessScope,
    update: impl FnOnce(&mut HarnessState) -> anyhow::Result<R>,
) -> anyhow::Result<(R, PathBuf)> {
    std::fs::create_dir_all(harness_state_dir)?;
    // Lock the file the kernel locks: the real file behind a state
    // symlink, so both writers contend on one lock directory.
    let state_path = resolved_state_file(&get_harness_state_path(harness_state_dir));
    let lock = lock_harness_state_file(&state_path)?;
    let mut state = load_harness_state(harness_state_dir, scope);
    let result = update(&mut state)?;
    lock.ensure_owned()?;
    let written = save_harness_state(harness_state_dir, &state)?;
    Ok((result, written))
}

#[must_use]
pub fn get_refinement_history_path(harness_state_dir: &Path) -> PathBuf {
    harness_state_dir.join(REFINEMENT_HISTORY_FILE_NAME)
}

/// One refinement outcome (applied-edit record), persisted for rollback.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct RefinementResult {
    pub id: String,
    pub summary: String,
    pub rationale: String,
    pub expected_outcome: String,
    pub applied_edits: Vec<AppliedRefinementEdit>,
    pub harness_state_path: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub rollback_of: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub scope: Option<HarnessScope>,
}

/// One applied (or failed) edit with before/after snapshots: the TS
/// `AppliedRefinementEdit extends RefinementEdit` shape — the planned
/// edit's own fields ride along with the snapshots.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct AppliedRefinementEdit {
    pub action: RefinementAction,
    pub kind: RefinementKind,
    pub id: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub title: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub content: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub path: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reference: Option<serde_json::Map<String, serde_json::Value>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub arguments: Option<serde_json::Map<String, serde_json::Value>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub metadata: Option<serde_json::Map<String, serde_json::Value>>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub before: Option<HarnessEntry>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub after: Option<HarnessEntry>,
    pub applied: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reason: Option<String>,
}

impl AppliedRefinementEdit {
    /// Start one applied-edit row from a planned edit (the TS wire shape
    /// carries the plan's own fields); the applying branch fills the
    /// action/kind/id resolution and the outcome fields.
    fn planned(
        edit: &planner::RefinementEdit,
        action: RefinementAction,
        kind: RefinementKind,
        id: String,
    ) -> Self {
        Self {
            action,
            kind,
            id,
            title: edit.title.clone(),
            content: edit.content.clone(),
            path: edit.path.clone(),
            reference: edit.reference.clone(),
            arguments: edit.arguments.clone(),
            metadata: edit.metadata.clone(),
            before: None,
            after: None,
            applied: false,
            error: None,
            reason: edit.reason.clone(),
        }
    }
}

#[must_use]
pub fn infer_refinement_result_scope(result: &RefinementResult) -> Option<HarnessScope> {
    if let Some(scope) = result.scope {
        return Some(scope);
    }
    let mut scopes: Vec<HarnessScope> = Vec::new();
    for edit in &result.applied_edits {
        let scope = edit
            .after
            .as_ref()
            .or(edit.before.as_ref())
            .and_then(|entry| entry.scope);
        if let Some(scope) = scope {
            if !scopes.contains(&scope) {
                scopes.push(scope);
            }
        }
    }
    (scopes.len() == 1).then(|| scopes[0])
}

/// Append a refinement to the global history log (JSONL).
///
/// # Errors
///
/// Error when the directory cannot be created, serialization fails, or the
/// history append fails.
pub fn append_global_refinement(
    harness_state_dir: &Path,
    result: &RefinementResult,
) -> anyhow::Result<PathBuf> {
    use std::io::Write;
    std::fs::create_dir_all(harness_state_dir)?;
    let history_path = get_refinement_history_path(harness_state_dir);
    let mut line = serde_json::to_string(result)?;
    line.push('\n');
    let mut options = std::fs::OpenOptions::new();
    options.create(true).append(true);
    crate::platform::perms::set_private_mode(&mut options);
    let mut file = options.open(&history_path)?;
    file.write_all(line.as_bytes())?;
    Ok(history_path)
}

/// Load the global refinement history; malformed lines are skipped.
#[must_use]
pub fn load_global_refinement_history(harness_state_dir: &Path) -> Vec<RefinementResult> {
    let history_path = get_refinement_history_path(harness_state_dir);
    let Ok(content) = std::fs::read_to_string(&history_path) else {
        return Vec::new();
    };
    let mut results = Vec::new();
    for line in content.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        if let Ok(mut result) = serde_json::from_str::<RefinementResult>(trimmed) {
            if result.scope.is_none() {
                result.scope = Some(HarnessScope::Global);
            }
            results.push(result);
        }
    }
    results
}

/// Merge global and session history by id; session entries win, inheriting an
/// existing scope when they carry none.
#[must_use]
pub fn merge_refinement_history(
    global: &[RefinementResult],
    session: &[RefinementResult],
) -> Vec<RefinementResult> {
    let mut by_id: std::collections::BTreeMap<String, RefinementResult> =
        std::collections::BTreeMap::default();
    for result in global {
        by_id.insert(result.id.clone(), result.clone());
    }
    for result in session {
        let entry = match by_id.get(&result.id) {
            Some(existing) if result.scope.is_none() && existing.scope.is_some() => {
                let mut merged = result.clone();
                merged.scope = existing.scope;
                merged
            }
            _ => result.clone(),
        };
        by_id.insert(result.id.clone(), entry);
    }
    by_id.into_values().collect()
}

pub(crate) fn compact_text(text: &str, max_length: usize) -> String {
    let normalized: String = text.split_whitespace().collect::<Vec<_>>().join(" ");
    if normalized.chars().count() <= max_length {
        return normalized;
    }
    let keep = max_length.saturating_sub(3);
    let truncated: String = normalized.chars().take(keep).collect();
    format!("{truncated}...")
}

/// Digest-notation notice body for a refinement.
#[must_use]
pub fn format_refinement_notice_body(result: &RefinementResult) -> String {
    let mut lines = vec![compact_text(
        &result.summary,
        DEFAULT_OVERVIEW_CONTENT_LIMIT,
    )];
    for edit in &result.applied_edits {
        if !edit.applied {
            continue;
        }
        let entry = edit.after.as_ref().or(edit.before.as_ref());
        let scope = entry
            .and_then(|entry| entry.scope)
            .or(result.scope)
            .unwrap_or(HarnessScope::Local);
        let title = entry.map_or(edit.id.as_str(), |entry| entry.title.as_str());
        let content = entry.map_or_default(|entry| entry.content.as_str());
        lines.push(format!(
            "- {} {} [{}] {}: {}",
            action_name(edit.action),
            kind_name(edit.kind),
            scope_prefix(scope, &edit.id),
            title,
            compact_text(content, DEFAULT_OVERVIEW_CONTENT_LIMIT)
        ));
    }
    lines.join("\n")
}

fn action_name(action: RefinementAction) -> &'static str {
    match action {
        RefinementAction::Create => "create",
        RefinementAction::Update => "update",
        RefinementAction::Delete => "delete",
    }
}

fn kind_name(kind: RefinementKind) -> &'static str {
    match kind {
        RefinementKind::Prompt => "prompt",
        RefinementKind::Memory => "memory",
        RefinementKind::Skill => "skill",
        RefinementKind::Subagent => "subagent",
        RefinementKind::Factory => "factory",
    }
}

fn scope_prefix(scope: HarnessScope, id: &str) -> String {
    format!(
        "{}:{id}",
        match scope {
            HarnessScope::Local => "local",
            HarnessScope::Global => "global",
        }
    )
}

pub mod executor;
pub mod planner;
pub mod ranking;

// Export the compact-text helper for the digest formatter.
pub(crate) use compact_text as compact_harness_text;

#[cfg(test)]
mod tests {
    use super::*;

    fn entry(id: &str, kind: RefinementKind, scope: HarnessScope, content: &str) -> HarnessEntry {
        HarnessEntry {
            id: id.to_string(),
            kind,
            title: format!("Entry {id}"),
            content: content.to_string(),
            path: format!("/h/{id}"),
            scope: Some(scope),
            reference: serde_json::Map::default(),
            arguments: serde_json::Map::default(),
            metadata: serde_json::Map::default(),
            source: "test".to_string(),
            created_at: "2024-01-01T00:00:00.000Z".to_string(),
            updated_at: "2024-01-01T00:00:00.000Z".to_string(),
            version: 1,
        }
    }

    #[test]
    fn harness_browser_delete_contends_on_the_state_symlink_target_lock() {
        let root = tempfile::tempdir().unwrap();
        let harness_dir = root.path().join("harness");
        std::fs::create_dir(&harness_dir).unwrap();
        let alias = get_harness_state_path(&harness_dir);
        let target = root.path().join("actual-state.json");
        std::os::unix::fs::symlink("../actual-state.json", &alias).unwrap();

        let mut state = empty_harness_state();
        state
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m1".to_string(),
                entry(
                    "m1",
                    RefinementKind::Memory,
                    HarnessScope::Global,
                    "original",
                ),
            );
        save_harness_state(&harness_dir, &state).unwrap();
        let rows = read_harness_entries(&harness_dir, HarnessScope::Global).unwrap();

        let lock = lock_harness_state_file(&target).unwrap();
        let before = std::fs::read(&target).unwrap();
        let error = delete_harness_entry_from_store(&harness_dir, &rows[0]).unwrap_err();
        assert!(error.to_string().contains("cannot lock harness state"));
        assert_eq!(std::fs::read(&target).unwrap(), before);
        drop(lock);

        delete_harness_entry_from_store(&harness_dir, &rows[0]).unwrap();
        assert!(std::fs::symlink_metadata(alias).unwrap().is_symlink());
        assert!(read_harness_entries(&harness_dir, HarnessScope::Global)
            .unwrap()
            .is_empty());
    }

    #[test]
    fn rejected_harness_update_preserves_saved_state() {
        let dir = tempfile::tempdir().unwrap();
        let state = empty_harness_state();
        let path = save_harness_state(dir.path(), &state).unwrap();
        let before = std::fs::read(&path).unwrap();
        let result: anyhow::Result<((), PathBuf)> =
            try_update_harness_state(dir.path(), HarnessScope::Global, |state| {
                state.schema = 99;
                anyhow::bail!("disabled before commit")
            });
        assert!(result.is_err());
        assert_eq!(std::fs::read(path).unwrap(), before);
    }

    #[test]
    fn workflow_memory_rewrite_is_exact_scoped_and_recoverable() {
        let dir = tempfile::tempdir().unwrap();
        let mut state = empty_harness_state();
        state
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m1".into(),
                entry(
                    "m1",
                    RefinementKind::Memory,
                    HarnessScope::Local,
                    "old memory",
                ),
            );
        state
            .entries
            .get_mut(&RefinementKind::Skill)
            .unwrap()
            .insert(
                "s1".into(),
                entry(
                    "s1",
                    RefinementKind::Skill,
                    HarnessScope::Local,
                    "untouched skill",
                ),
            );
        let path = save_harness_state(dir.path(), &state).unwrap();
        let global_dir = tempfile::tempdir().unwrap();
        let mut global_state = empty_harness_state();
        global_state
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "g1".into(),
                entry(
                    "g1",
                    RefinementKind::Memory,
                    HarnessScope::Global,
                    "global memory",
                ),
            );
        let global_path = save_harness_state(global_dir.path(), &global_state).unwrap();
        let global_before = std::fs::read(&global_path).unwrap();
        let before = std::fs::read(&path).unwrap();
        let mut memories = read_workflow_memories(dir.path(), HarnessScope::Local).unwrap();
        memories[0].title = "Clean memory".into();
        memories[0].content = "verified fact".into();
        memories[0].path = "repaired".into();
        let output = serde_json::to_value(&memories).unwrap();

        let backup = apply_workflow_memories(dir.path(), HarnessScope::Local, &output)
            .unwrap()
            .unwrap();
        assert_eq!(std::fs::read(backup).unwrap(), before);
        let rewritten = load_harness_state(dir.path(), HarnessScope::Local);
        let memory = &rewritten.entries[&RefinementKind::Memory]["m1"];
        assert_eq!(memory.title, "Clean memory");
        assert_eq!(memory.content, "verified fact");
        assert_eq!(memory.path, "repaired");
        assert_eq!(memory.version, 2);
        assert_eq!(
            rewritten.entries[&RefinementKind::Skill]["s1"],
            state.entries[&RefinementKind::Skill]["s1"]
        );
        assert_eq!(std::fs::read(global_path).unwrap(), global_before);

        let after = std::fs::read(&path).unwrap();
        assert!(
            apply_workflow_memories(dir.path(), HarnessScope::Local, &output).is_err(),
            "a stale version must not overwrite a newer memory"
        );
        assert_eq!(std::fs::read(path).unwrap(), after);
    }

    #[test]
    fn factory_opt_in_reads_leniently_and_fails_closed() {
        let tmp = tempfile::tempdir().unwrap();
        // No settings file: the opt-in default is disabled.
        assert!(!factory_enabled(tmp.path()));
        // The enabled shape the settings surface writes.
        std::fs::write(
            tmp.path().join(FACTORY_SETTINGS_FILE_NAME),
            r#"{"factory": {"enabled": true}, "compaction": {"enabled": true}}"#,
        )
        .unwrap();
        assert!(factory_enabled(tmp.path()));
        // An explicit false stays disabled.
        std::fs::write(
            tmp.path().join(FACTORY_SETTINGS_FILE_NAME),
            r#"{"factory": {"enabled": false}}"#,
        )
        .unwrap();
        assert!(!factory_enabled(tmp.path()));
        // A wrong-typed value reads as unset, which means disabled.
        std::fs::write(
            tmp.path().join(FACTORY_SETTINGS_FILE_NAME),
            r#"{"factory": {"enabled": "yes"}, "factory.enabled": true}"#,
        )
        .unwrap();
        assert!(!factory_enabled(tmp.path()));
        // A missing key is unset.
        std::fs::write(
            tmp.path().join(FACTORY_SETTINGS_FILE_NAME),
            r#"{"compaction": {}}"#,
        )
        .unwrap();
        assert!(!factory_enabled(tmp.path()));
        // A corrupt document reads as the disabled default, never a crash.
        std::fs::write(tmp.path().join(FACTORY_SETTINGS_FILE_NAME), "{ not json").unwrap();
        assert!(!factory_enabled(tmp.path()));
    }

    #[test]
    fn state_round_trips_and_degrades_gracefully() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = get_global_harness_state_dir(tmp.path());

        let state = load_harness_state(&dir, HarnessScope::Global);
        assert!(state.refinements.is_empty());

        let mut state = empty_harness_state();
        state
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m1".to_string(),
                entry("m1", RefinementKind::Memory, HarnessScope::Global, "a fact"),
            );
        save_harness_state(&dir, &state).unwrap();
        let loaded = load_harness_state(&dir, HarnessScope::Global);
        assert_eq!(
            loaded.entries[&RefinementKind::Memory]["m1"].content,
            "a fact"
        );

        std::fs::write(get_harness_state_path(&dir), "not json").unwrap();
        assert!(
            load_harness_state(&dir, HarnessScope::Global).entries[&RefinementKind::Memory]
                .is_empty()
        );
    }

    #[test]
    fn harness_save_takes_exactly_one_fsync() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = get_global_harness_state_dir(tmp.path());
        let mut state = empty_harness_state();
        state
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m1".to_string(),
                entry("m1", RefinementKind::Memory, HarnessScope::Global, "a fact"),
            );
        let expected = format!("{}\n", serde_json::to_string_pretty(&state).unwrap());
        let before = crate::settings::storage::opt_in_fsync_calls();
        let written = save_harness_state(&dir, &state).unwrap();
        assert_eq!(
            crate::settings::storage::opt_in_fsync_calls(),
            before + 1,
            "the harness save must flush the temp file before the rename"
        );
        assert_eq!(written, get_harness_state_path(&dir));
        assert_eq!(
            std::fs::read_to_string(get_harness_state_path(&dir)).unwrap(),
            expected
        );
    }

    #[test]
    fn concurrent_update_harness_state_writes_all_land() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = get_global_harness_state_dir(tmp.path());
        // Each round, two fresh writers race one read-modify-write. The lock
        // is unfair and its wait is bounded (~1s, shared with the kernel), so
        // no writer loops back into it while the other polls: a waiter faces
        // one foreign hold.
        for round in 0..40u32 {
            std::thread::scope(|scope| {
                for worker in 0..2u32 {
                    let dir = &dir;
                    scope.spawn(move || {
                        let id = format!("m-{worker}-{round}");
                        update_harness_state(dir, HarnessScope::Global, |state| {
                            let memories = state.entries.get_mut(&RefinementKind::Memory).unwrap();
                            memories.insert(
                                id.clone(),
                                entry(&id, RefinementKind::Memory, HarnessScope::Global, "a fact"),
                            );
                            memories.len()
                        })
                        .unwrap();
                    });
                }
            });
        }
        let loaded = load_harness_state(&dir, HarnessScope::Global);
        assert_eq!(loaded.entries[&RefinementKind::Memory].len(), 80);
    }

    #[test]
    fn merge_prefixed_local_conflicts() {
        let mut global = empty_harness_state();
        global
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m1".to_string(),
                entry(
                    "m1",
                    RefinementKind::Memory,
                    HarnessScope::Global,
                    "global fact",
                ),
            );
        let mut local = empty_harness_state();
        local
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m1".to_string(),
                entry(
                    "m1",
                    RefinementKind::Memory,
                    HarnessScope::Local,
                    "local fact",
                ),
            );
        local
            .entries
            .get_mut(&RefinementKind::Memory)
            .unwrap()
            .insert(
                "m2".to_string(),
                entry(
                    "m2",
                    RefinementKind::Memory,
                    HarnessScope::Local,
                    "local only",
                ),
            );
        let merged = merge_harness_states(&global, Some(&local));
        let memories = &merged.entries[&RefinementKind::Memory];
        assert_eq!(memories.len(), 3);
        assert_eq!(memories["m1"].scope, Some(HarnessScope::Global));
        assert_eq!(memories["local:m1"].scope, Some(HarnessScope::Local));
        assert_eq!(memories["m2"].content, "local only");
    }

    #[test]
    fn history_append_load_merge() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = get_global_harness_state_dir(tmp.path());
        let result = RefinementResult {
            id: "r1".to_string(),
            summary: "add a memory".to_string(),
            rationale: "reused twice".to_string(),
            expected_outcome: "faster routing".to_string(),
            applied_edits: vec![],
            harness_state_path: get_harness_state_path(&dir).display().to_string(),
            rollback_of: None,
            scope: None,
        };
        append_global_refinement(&dir, &result).unwrap();
        let loaded = load_global_refinement_history(&dir);
        assert_eq!(loaded.len(), 1);
        assert_eq!(loaded[0].scope, Some(HarnessScope::Global));

        let mut session_result = result;
        session_result.summary = "session version".to_string();
        let merged = merge_refinement_history(&loaded, &[session_result]);
        assert_eq!(merged.len(), 1);
        assert_eq!(merged[0].summary, "session version");
        assert_eq!(merged[0].scope, Some(HarnessScope::Global));
    }

    #[test]
    fn notice_body_digest_notation() {
        let result = RefinementResult {
            id: "r1".to_string(),
            summary: "created a memory about the flaky test".to_string(),
            rationale: String::new(),
            expected_outcome: String::new(),
            applied_edits: vec![AppliedRefinementEdit {
                action: RefinementAction::Create,
                kind: RefinementKind::Memory,
                id: "m1".to_string(),
                before: None,
                after: Some(entry(
                    "m1",
                    RefinementKind::Memory,
                    HarnessScope::Global,
                    "dup tests are flaky",
                )),
                applied: true,
                error: None,
                reason: None,
                title: None,
                content: None,
                path: None,
                reference: None,
                arguments: None,
                metadata: None,
            }],
            harness_state_path: String::new(),
            rollback_of: None,
            scope: None,
        };
        let body = format_refinement_notice_body(&result);
        assert!(body.starts_with("created a memory about the flaky test"));
        assert!(body.contains("- create memory [global:m1] Entry m1: dup tests are flaky"));

        assert_eq!(
            infer_refinement_result_scope(&result),
            Some(HarnessScope::Global)
        );
    }
}
