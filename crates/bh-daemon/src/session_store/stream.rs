//! Streaming read-only views of a session file, for a windowed store that must not hold the
//! whole history: the session tree, the fork-message list, the branch export, and the
//! root-to-entry path a fork copies. Each pass reads one row at a time.

use super::{
    child_usage, fs, json, BilledRowSinkSlot, BufRead, Context, Deserialize, HashMap, Path, Result,
    SessionEntry, SessionFile, Value, Write,
};
use crate::session_tree::LabelState;
use std::collections::HashSet;

/// A string longer than this is cut in a tree node: the tree only previews rows.
const TREE_STRING_LIMIT: usize = 512;

/// The row envelope, enough to rebuild the parent chain without decoding the body.
#[derive(Deserialize)]
struct RowLinks {
    id: String,
    #[serde(rename = "parentId", default)]
    parent_id: Option<String>,
    #[serde(rename = "type")]
    type_: String,
}

/// Decode every row after the header in file order; unparsable rows are skipped like the
/// full loader skips them.
fn for_each_row<T: serde::de::DeserializeOwned>(
    path: &Path,
    mut visit: impl FnMut(T) -> Result<()>,
) -> Result<()> {
    let file =
        fs::File::open(path).with_context(|| format!("read session file {}", path.display()))?;
    let mut lines = std::io::BufReader::new(file).lines();
    for line in lines.by_ref() {
        if !line?.trim().is_empty() {
            break;
        }
    }
    for line in lines {
        let line = line?;
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        if let Ok(row) = serde_json::from_str::<T>(trimmed) {
            visit(row)?;
        }
    }
    Ok(())
}

fn bound_string(text: &mut String) {
    if text.len() > TREE_STRING_LIMIT {
        let mut end = TREE_STRING_LIMIT;
        while !text.is_char_boundary(end) {
            end -= 1;
        }
        text.truncate(end);
        text.push('…');
    }
}

/// Message content cut to what a tree row previews: the text, the tool-call name, and the
/// block type; thinking, arguments, signatures, and image data are dropped.
fn lean_content(content: Value) -> Option<Value> {
    match content {
        Value::String(mut text) => {
            bound_string(&mut text);
            Some(Value::String(text))
        }
        Value::Array(blocks) => Some(Value::Array(
            blocks
                .into_iter()
                .filter_map(|block| {
                    let Value::Object(block) = block else {
                        return None;
                    };
                    Some(Value::Object(
                        block
                            .into_iter()
                            .filter(|(key, _)| matches!(key.as_str(), "type" | "text" | "name"))
                            .map(|(key, mut value)| {
                                if let Value::String(text) = &mut value {
                                    bound_string(text);
                                }
                                (key, value)
                            })
                            .collect(),
                    ))
                })
                .collect(),
        )),
        Value::Null | Value::Bool(_) | Value::Number(_) | Value::Object(_) => None,
    }
}

/// An entry reduced to the fields a tree row shows: the scalar fields, the message's scalar
/// fields, and the lean content. Nested payloads (usage, details, custom data) stay in the file.
fn lean_entry(entry: Value) -> Value {
    let Value::Object(fields) = entry else {
        return entry;
    };
    Value::Object(
        fields
            .into_iter()
            .filter_map(|(key, value)| {
                let value = match (key.as_str(), value) {
                    ("message", Value::Object(message)) => Some(lean_entry(Value::Object(message))),
                    ("content", content) => lean_content(content),
                    (_, Value::String(mut text)) => {
                        bound_string(&mut text);
                        Some(Value::String(text))
                    }
                    (_, scalar @ (Value::Null | Value::Bool(_) | Value::Number(_))) => Some(scalar),
                    (_, Value::Array(_) | Value::Object(_)) => None,
                };
                value.map(|value| (key, value))
            })
            .collect(),
    )
}

/// The ids on the root-to-`leaf_id` path, guarded against a parent cycle.
fn path_ids(parents: &HashMap<String, Option<String>>, leaf_id: &str) -> HashSet<String> {
    let mut ids = HashSet::new();
    let mut current = Some(leaf_id);
    while let Some(id) = current {
        if !parents.contains_key(id) || !ids.insert(id.to_string()) {
            break;
        }
        current = parents[id].as_deref();
    }
    ids
}

impl SessionFile {
    /// The flat tree of the file at `path` (every row, file order, labels attached) with
    /// each entry reduced to its preview fields, so a very large session's tree stays small.
    pub(crate) fn stream_flat_tree(path: &Path) -> Result<Vec<Value>> {
        let mut labels = LabelState::default();
        let mut entries = Vec::new();
        for_each_row(path, |entry: SessionEntry| {
            labels.record(&entry);
            entries.push(lean_entry(serde_json::to_value(&entry)?));
            Ok(())
        })?;
        Ok(entries
            .into_iter()
            .map(|entry| crate::session_tree::labelled_node(entry, &labels))
            .collect())
    }

    /// The user messages with text in the file at `path`, file order.
    pub(crate) fn stream_user_messages(path: &Path) -> Result<Vec<Value>> {
        let mut messages = Vec::new();
        for_each_row(path, |entry: SessionEntry| {
            if let Some(text) = crate::session_tree::user_entry_text(&entry) {
                if !text.is_empty() {
                    messages.push(json!({ "entryId": entry.id, "text": text }));
                }
            }
            Ok(())
        })?;
        Ok(messages)
    }

    /// Write the root-to-`leaf_id` path of the file at `source` to `output`, re-chained
    /// linearly under `header`, one row at a time.
    pub(crate) fn stream_branch_export(
        source: &Path,
        leaf_id: Option<&str>,
        header: &Value,
        output: &Path,
    ) -> Result<()> {
        let mut parents = HashMap::new();
        for_each_row(source, |row: RowLinks| {
            parents.insert(row.id, row.parent_id);
            Ok(())
        })?;
        let on_branch = leaf_id
            .map(|leaf| path_ids(&parents, leaf))
            .unwrap_or_default();
        drop(parents);
        let mut out = std::io::BufWriter::new(
            fs::File::create(output).with_context(|| format!("writing {}", output.display()))?,
        );
        writeln!(out, "{}", serde_json::to_string(header)?)?;
        let mut previous: Option<String> = None;
        for_each_row(source, |entry: SessionEntry| {
            if !on_branch.contains(&entry.id) {
                return Ok(());
            }
            let mut value = serde_json::to_value(&entry)?;
            value["parentId"] = previous.take().map_or(Value::Null, Value::String);
            previous = Some(entry.id);
            writeln!(out, "{}", serde_json::to_string(&value)?)?;
            Ok(())
        })?;
        out.flush()?;
        Ok(())
    }

    /// A store of the same session holding only the root-to-`target_id` path and the label
    /// rows: all a fork from `target_id` reads. `None` when the entry is not in the file.
    pub(crate) fn open_path_to(&self, target_id: &str) -> Result<Option<SessionFile>> {
        let mut parents = HashMap::new();
        let mut label_ids = HashSet::new();
        for_each_row(&self.path, |row: RowLinks| {
            if row.type_ == "label" {
                label_ids.insert(row.id.clone());
            }
            parents.insert(row.id, row.parent_id);
            Ok(())
        })?;
        let mut wanted = path_ids(&parents, target_id);
        if wanted.is_empty() {
            return Ok(None);
        }
        wanted.extend(label_ids);
        drop(parents);
        let mut path_store = SessionFile {
            path: self.path.clone(),
            header: self.header.clone(),
            entries: Vec::new(),
            by_id: HashMap::new(),
            chain: Vec::new(),
            leaf_id: None,
            branch_roles: Some(HashMap::new()),
            window: None,
            lease: self.lease.clone(),
            child_usage_recovery: child_usage::ChildUsageRecovery::default(),
            anthropic_warning_shown: false,
            skipped_lines: 0,
            billed_row_sink: BilledRowSinkSlot::default(),
        };
        for_each_row(&self.path, |entry: SessionEntry| {
            if wanted.contains(&entry.id) {
                path_store.index_entry(entry);
            }
            Ok(())
        })?;
        Ok(Some(path_store))
    }
}
