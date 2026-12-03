//! The group harness scope: entries shared by every session of one session group.
//!
//! A session's group is the label stored in `<agent dir>/agents-view-groups/<root session id>`
//! (the file the agents view and the web sidebar write). Subagents belong to the group
//! of their root session. Group entries live in `<agent dir>/harness/groups/<name>/`,
//! the same store layout as the global and local scopes.

use std::path::{Path, PathBuf};

use super::get_global_harness_state_dir;

const GROUP_LABELS_DIR_NAME: &str = "agents-view-groups";
const GROUP_STORES_DIR_NAME: &str = "groups";
const SESSION_ARTIFACTS_DIR_NAME: &str = "session-artifacts";

/// Where a session finds its group label; resolved on every use because the
/// user can regroup a running session.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct GroupLookup {
    pub agent_dir: PathBuf,
    pub root_session_id: String,
}

/// A resolved session group: its label and its harness store directory.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SessionGroup {
    pub name: String,
    pub dir: PathBuf,
}

impl GroupLookup {
    /// The lookup for a session whose artifact dir lies under the agent dir's
    /// `session-artifacts`: the first path component below it is the root session.
    #[must_use]
    pub fn for_artifact_dir(agent_dir: &Path, session_artifact_dir: &Path) -> Option<Self> {
        let root = session_artifact_dir
            .strip_prefix(agent_dir.join(SESSION_ARTIFACTS_DIR_NAME))
            .ok()?
            .components()
            .next()?
            .as_os_str()
            .to_str()?;
        Some(Self {
            agent_dir: agent_dir.to_path_buf(),
            root_session_id: root.to_string(),
        })
    }

    /// The session's current group, or `None` when it has none.
    #[must_use]
    pub fn resolve(&self) -> Option<SessionGroup> {
        let label = std::fs::read_to_string(
            self.agent_dir
                .join(GROUP_LABELS_DIR_NAME)
                .join(&self.root_session_id),
        )
        .ok()?;
        let name = label.trim();
        (!name.is_empty()).then(|| SessionGroup {
            name: name.to_string(),
            dir: get_group_harness_state_dir(&self.agent_dir, name),
        })
    }
}

/// The store directory of one group; the name is reduced to a file-safe slug.
#[must_use]
pub fn get_group_harness_state_dir(agent_dir: &Path, group_name: &str) -> PathBuf {
    let mut slug = String::new();
    for ch in group_name.chars() {
        if ch.is_alphanumeric() || ch == '_' {
            slug.push(ch);
        } else if !slug.ends_with('-') {
            slug.push('-');
        }
    }
    get_global_harness_state_dir(agent_dir)
        .join(GROUP_STORES_DIR_NAME)
        .join(slug.trim_matches('-'))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn child_sessions_resolve_their_root_sessions_group() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = tmp.path();
        let labels = agent.join(GROUP_LABELS_DIR_NAME);
        std::fs::create_dir_all(&labels).unwrap();
        std::fs::write(labels.join("root-1"), "Side Projects\n").unwrap();
        let child = agent.join("session-artifacts/root-1/session-artifacts/child-9");
        let lookup = GroupLookup::for_artifact_dir(agent, &child).unwrap();
        assert_eq!(
            lookup.resolve(),
            Some(SessionGroup {
                name: "Side Projects".into(),
                dir: agent.join("harness/groups/Side-Projects"),
            })
        );
        let other =
            GroupLookup::for_artifact_dir(agent, &agent.join("session-artifacts/root-2")).unwrap();
        assert_eq!(other.resolve(), None);
    }
}
