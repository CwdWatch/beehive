//! The agent inbox: the daemon-owned store where machine-generated
//! kernel notices (`bash.completed`, `factory.progress`, agent
//! messages, child lifecycle terminals, and heartbeat fires) accumulate
//! per session instead of steering their full rows, plus the
//! `rlm.inbox.read`/`rlm.inbox.count` host requests the agent reads
//! them with. The durable journal (`inbox.jsonl` under the session dir)
//! replays on open, so a daemon restart keeps unread messages. A bash
//! completion the kernel collected through its handle withdraws its
//! message (`bash.consumed`), so a collected job leaves nothing
//! waiting.

pub mod reminders;

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};

use crate::kernel::shared::{host_handler, HostRequestHandlers};

use super::bash_notices::KernelNotice;
use super::messages::{ASYNC_BASH_COMPLETION_CUSTOM_TYPE, FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE};
use bh_types::ai::UserContent;
use bh_types::session::CustomMessage;

/// The kernel host request that drains and returns the waiting messages
/// (all of them, or the subset a targeted-read filter narrows to).
pub const INBOX_READ_REQUEST_TYPE: &str = "rlm.inbox.read";
/// The kernel host request that counts the waiting messages.
pub const INBOX_COUNT_REQUEST_TYPE: &str = "rlm.inbox.count";
/// The journal file one session's inbox appends under its session dir.
pub const INBOX_JOURNAL_FILE: &str = "inbox.jsonl";
/// The notice clause while the journal's last write failed: the inbox
/// stays memory-only until a write succeeds again (nano-rlm's
/// `inbox_error` visibility — the notice names the degradation).
pub const INBOX_PERSISTENCE_ERROR_CLAUSE: &str =
    "(inbox persistence failed; messages are memory-only)";

/// The `bash.completed` notice class label.
pub const INBOX_CLASS_BASH_DONE: &str = "bash-done";
/// The `factory.progress` notice class label.
pub const INBOX_CLASS_FACTORY_PROGRESS: &str = "factory-progress";
/// The agent-message class label: one delivered `agent_message.send`
/// row (parent/sibling/child traffic) routed into the inbox.
pub const INBOX_CLASS_AGENT_MESSAGE: &str = "agent-message";
/// The child-exit class label: one `rlm_child_terminal_notice` row (a
/// child that ended without a reply or was cancelled).
pub const INBOX_CLASS_CHILD_EXITED: &str = "child-exited";
/// The child-failure class label: one `rlm_child_failure` row.
pub const INBOX_CLASS_CHILD_FAILED: &str = "child-failed";
/// The heartbeat class label: one fired scheduled heartbeat's prompt.
pub const INBOX_CLASS_HEARTBEAT: &str = "heartbeat";

/// The coalescing batch state the daemon's notice sink owns: the
/// arrivals the currently queued short-notice row covers (reset when the
/// row delivers or clears).
pub type InboxArrivals = std::sync::Arc<std::sync::Mutex<Vec<InboxMessage>>>;

/// The daemon's post-drain seam: every successful `rlm.inbox.read` runs
/// it so the queued wake rows can retract or re-render over what is left
/// (a drained store leaves no stale notice or reminder behind).
pub type InboxReadHook = std::sync::Arc<dyn Fn(&std::sync::Arc<SessionInbox>) + Send + Sync>;

/// One inbox message: the same text the notice row carries, its arrival
/// time, and the notice's metadata. The wire and journal shapes are one
/// (camelCase, like the TS-era notice rows).
#[derive(Debug, Clone, PartialEq, serde::Serialize, serde::Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct InboxMessage {
    pub id: String,
    pub class: String,
    /// Epoch milliseconds of the message's arrival.
    pub arrived_at_ms: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub sender: Option<String>,
    pub text: String,
    #[serde(default)]
    pub meta: Value,
}

/// The inbox projection of one routed kernel notice: the class label, the
/// sender (the command for a bash completion, the run id for a factory
/// milestone), the row's text, and its metadata. `None` for rows the
/// inbox does not route.
#[derive(Debug, Clone)]
pub struct InboxNotice {
    pub class: &'static str,
    pub sender: Option<String>,
    pub text: String,
    pub meta: Value,
}

/// Sender-selected urgency for an agent-message inbox entry. Other notice
/// classes always use `Default`, even when their class-specific metadata
/// happens to contain a `priority` field.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, PartialOrd, Ord)]
pub enum InboxPriority {
    Low,
    #[default]
    Default,
    Medium,
    High,
}

impl InboxPriority {
    #[must_use]
    pub fn parse(value: &str) -> Option<Self> {
        match value {
            "low" => Some(Self::Low),
            "default" => Some(Self::Default),
            "medium" => Some(Self::Medium),
            "high" => Some(Self::High),
            _ => None,
        }
    }
}

impl InboxNotice {
    /// The effective recipient-side priority. Missing or malformed metadata
    /// keeps the historical count-notice behavior.
    #[must_use]
    pub fn priority(&self) -> InboxPriority {
        if self.class != INBOX_CLASS_AGENT_MESSAGE {
            return InboxPriority::Default;
        }
        self.meta
            .get("priority")
            .and_then(Value::as_str)
            .and_then(InboxPriority::parse)
            .unwrap_or_default()
    }
}

impl InboxMessage {
    /// The journaled message's effective recipient-side priority.
    #[must_use]
    pub fn priority(&self) -> InboxPriority {
        if self.class != INBOX_CLASS_AGENT_MESSAGE {
            return InboxPriority::Default;
        }
        self.meta
            .get("priority")
            .and_then(Value::as_str)
            .and_then(InboxPriority::parse)
            .unwrap_or_default()
    }
}

/// The targeted-read filter for `rlm.inbox.read` (`rlm.inbox.read()` in
/// Python): every set field narrows the read (`ANDed`), an all-`None`
/// filter reads everything. The wire shape is camelCase, like the
/// message rows.
///
/// The shape is STRICT: an unknown field is a request error, never a
/// silently empty filter that would drain the whole inbox — a typo has
/// to fail closed. `type` is reserved for the host-request envelope's
/// routing key (the read handler strips it), so no filter field may
/// ever take that name.
#[derive(Debug, Clone, Default, PartialEq, serde::Deserialize)]
#[serde(rename_all = "camelCase", default, deny_unknown_fields)]
pub struct InboxReadFilter {
    /// Exact sender match (the command, the run id, or the agent name).
    pub sender: Option<String>,
    /// Exact class match (`bash-done`, `factory-progress`, `agent-message`).
    pub class: Option<String>,
    /// Arrival lower bound, inclusive (epoch milliseconds).
    pub since_ms: Option<u64>,
    /// Arrival upper bound, exclusive (epoch milliseconds).
    pub before_ms: Option<u64>,
}

impl InboxReadFilter {
    /// Whether the filter narrows the read at all (an all-`None` filter
    /// is the unfiltered drain).
    #[must_use]
    pub fn is_empty(&self) -> bool {
        self.sender.is_none()
            && self.class.is_none()
            && self.since_ms.is_none()
            && self.before_ms.is_none()
    }

    fn matches(&self, message: &InboxMessage) -> bool {
        self.sender
            .as_deref()
            .is_none_or(|sender| message.sender.as_deref() == Some(sender))
            && self
                .class
                .as_deref()
                .is_none_or(|class| message.class == class)
            && self
                .since_ms
                .is_none_or(|since| message.arrived_at_ms >= since)
            && self
                .before_ms
                .is_none_or(|before| message.arrived_at_ms < before)
    }
}

/// Which inbox class a kernel notice's custom type routes to, if any.
#[must_use]
pub fn inbox_class_for_custom_type(custom_type: &str) -> Option<&'static str> {
    match custom_type {
        ASYNC_BASH_COMPLETION_CUSTOM_TYPE => Some(INBOX_CLASS_BASH_DONE),
        FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE => Some(INBOX_CLASS_FACTORY_PROGRESS),
        _ => None,
    }
}

/// The inbox fields of one `bash.completed` or `factory.progress` notice.
#[must_use]
pub fn inbox_notice_fields(notice: &KernelNotice) -> Option<InboxNotice> {
    let class = inbox_class_for_custom_type(&notice.row.custom_type)?;
    let text = match &notice.row.content {
        UserContent::Text(text) => text.clone(),
        UserContent::Blocks(_) => return None,
    };
    let mut meta = notice.row.details.clone().unwrap_or(Value::Null);
    // The bash event's exit class rides beside the raw code: the handle
    // identity (pid + command) plus one word a targeted read can act on
    // without decoding the code.
    if class == INBOX_CLASS_BASH_DONE && meta.is_object() {
        if let Some(exit_class) = meta.get("exitCode").and_then(Value::as_i64).map(|code| {
            if code == 0 {
                "success"
            } else {
                "failure"
            }
        }) {
            meta["exitClass"] = json!(exit_class);
        }
    }
    let sender = match class {
        INBOX_CLASS_BASH_DONE => meta.get("command").and_then(Value::as_str),
        INBOX_CLASS_FACTORY_PROGRESS => meta.get("runId").and_then(Value::as_str),
        _ => None,
    };
    Some(InboxNotice {
        class,
        sender: sender.map(str::to_string),
        text,
        meta,
    })
}

/// The inbox projection of one reserved child-status custom row (the
/// daemon's `rlm_child_terminal_notice`/`rlm_child_failure` wire forms):
/// the lifecycle class, the child's session name as the sender, the
/// row's text as the message, and the row's details as the metadata.
/// `None` for any row that is not a reserved child-status kind or that
/// carries no text content.
#[must_use]
pub fn child_status_notice_fields(custom: &Value) -> Option<InboxNotice> {
    let class = match custom.get("customType").and_then(Value::as_str)? {
        super::rlm_notices::RLM_CHILD_TERMINAL_NOTICE_CUSTOM_TYPE => INBOX_CLASS_CHILD_EXITED,
        super::rlm_notices::RLM_CHILD_FAILURE_CUSTOM_TYPE => INBOX_CLASS_CHILD_FAILED,
        _ => return None,
    };
    let text = match custom.get("content") {
        Some(Value::String(text)) => text.clone(),
        _ => return None,
    };
    let meta = custom.get("details").cloned().unwrap_or(Value::Null);
    let sender = meta
        .get("sessionName")
        .and_then(Value::as_str)
        .map(str::to_string);
    Some(InboxNotice {
        class,
        sender,
        text,
        meta,
    })
}

/// The inbox projection of one fired heartbeat's delivery row (the
/// scheduled turn the fire would have injected): the `heartbeat` class,
/// the job id as the sender, and the delivery row's text and details.
#[must_use]
pub fn heartbeat_notice_fields(job_id: &str, row: &CustomMessage) -> Option<InboxNotice> {
    let text = match &row.content {
        UserContent::Text(text) => text.clone(),
        UserContent::Blocks(_) => return None,
    };
    Some(InboxNotice {
        class: INBOX_CLASS_HEARTBEAT,
        sender: Some(job_id.to_string()),
        text,
        meta: row.details.clone().unwrap_or(Value::Null),
    })
}

#[derive(Debug, Default)]
struct InboxState {
    messages: Vec<InboxMessage>,
    next_id: u64,
}

/// The per-session inbox store: the in-memory waiting messages plus the
/// durable journal under the session dir. `read` drains; `count`
/// summarizes; every push and drain appends one journal record, and
/// `open` replays the journal so a daemon restart keeps unread
/// messages.
pub struct SessionInbox {
    journal: Option<PathBuf>,
    state: Mutex<InboxState>,
    /// The journal's degradation, surfaced in the notice text (the
    /// [`INBOX_PERSISTENCE_ERROR_CLAUSE`] rides it): a failed append sets
    /// it and only a full rewrite that re-persists the pending set clears
    /// it (an unreadable journal never rewrites, so its instance keeps
    /// the slot). `append_journal` owns it; a separate slot because it
    /// runs under the state lock.
    persistence_error: Mutex<Option<String>>,
    /// The daemon's post-drain seam (set once at session build): every
    /// successful read runs it so the queued wake rows can retract or
    /// re-render over what is left.
    read_hook: Mutex<Option<InboxReadHook>>,
}

impl std::fmt::Debug for SessionInbox {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter
            .debug_struct("SessionInbox")
            .field("journal", &self.journal)
            .field("state", &self.state)
            .finish_non_exhaustive()
    }
}

/// One journal record: a message arrival, a drain marker, one
/// message's withdrawal (the consumed-bash path), or the id counter's
/// high-water mark (compaction persists it so a drained restart never
/// reuses a spent id).
#[derive(Debug, serde::Serialize, serde::Deserialize)]
#[serde(tag = "kind", rename_all = "camelCase")]
enum InboxRecord {
    Message(InboxMessage),
    Drained,
    /// The id of one withdrawn message.
    Withdrawn {
        id: String,
    },
    /// A targeted read's taken ids: replay drops exactly these, so a
    /// partial drain never clears the messages it did not return.
    #[serde(rename_all = "camelCase")]
    Read {
        ids: Vec<String>,
    },
    #[serde(rename_all = "camelCase")]
    Counter {
        next_id: u64,
    },
}

impl SessionInbox {
    /// Open the inbox over one session dir: replay the journal and
    /// rewrite it compacted to the pending messages (bounded growth
    /// across restarts). A missing journal starts empty; a journal
    /// that cannot be read starts empty but stays untouched — and the
    /// instance stays memory-only, never appending, so nothing it does
    /// can obscure the records a later open reads; journal write
    /// failures degrade to in-process durability only.
    #[must_use]
    pub fn open(dir: Option<&Path>) -> Self {
        // The artifact dir may not exist yet on a fresh session; the
        // journal append creates the file but never the directory.
        if let Some(dir) = dir {
            let _ = std::fs::create_dir_all(dir);
        }
        let journal = dir.map(|dir| dir.join(INBOX_JOURNAL_FILE));
        let (messages, next_id, readable) = journal
            .as_deref()
            .map_or((Vec::new(), 0, true), replay_journal);
        // Unreadable records are out of reach: a drain appended now
        // would erase them for a future readable replay, so the
        // memory-only instance detaches from the path entirely (the
        // open's compaction is the one write an unreadable journal
        // would have taken, and it is skipped the same way).
        // The detached instance can never persist, so the degradation is
        // named from the first notice on (only a full rewrite clears the
        // slot, and an unreadable journal never rewrites).
        let unreadable_error = (!readable).then(|| {
            journal.as_ref().map_or_else(
                || "inbox journal unreadable".to_string(),
                |path| format!("{}: unreadable", path.display()),
            )
        });
        let inbox = Self {
            journal: if readable { journal } else { None },
            state: Mutex::new(InboxState { messages, next_id }),
            persistence_error: Mutex::new(unreadable_error),
            read_hook: Mutex::new(None),
        };
        if readable {
            inbox.compact_journal();
        }
        inbox
    }

    /// The journal path this store writes (the reopen/reuse seam).
    #[must_use]
    pub fn journal_path(&self) -> Option<PathBuf> {
        self.journal.clone()
    }

    /// Open the store for one session dir, REUSING the existing store
    /// when it already serves the same journal: a failed build can leave
    /// its published store writable while the next attempt reopens the
    /// same journal, and a fresh open's compaction would race those
    /// appends. A different journal (or none) opens fresh.
    #[must_use]
    pub fn open_or_reuse(
        existing: Option<&std::sync::Arc<SessionInbox>>,
        dir: Option<&Path>,
    ) -> std::sync::Arc<SessionInbox> {
        let wanted = dir.map(|dir| dir.join(INBOX_JOURNAL_FILE));
        if let (Some(existing), Some(wanted)) = (existing, wanted.as_deref()) {
            if existing.journal_path().as_deref() == Some(wanted) {
                return std::sync::Arc::clone(existing);
            }
        }
        std::sync::Arc::new(Self::open(dir))
    }

    /// Install the daemon's post-drain seam (the worker's wake-row
    /// refresh); the kernel's read handler runs it after every drain.
    pub fn set_read_hook(&self, hook: InboxReadHook) {
        *self
            .read_hook
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner) = Some(hook);
    }

    /// The installed post-drain seam, when one is set.
    #[must_use]
    pub fn read_hook(&self) -> Option<InboxReadHook> {
        self.read_hook
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone()
    }

    /// The in-memory inbox (no journal).
    #[must_use]
    pub fn in_memory() -> Self {
        Self {
            journal: None,
            state: Mutex::new(InboxState::default()),
            read_hook: Mutex::new(None),
            persistence_error: Mutex::new(None),
        }
    }

    /// The journal's last write failure, while the inbox is memory-only:
    /// the notice texts carry the [`INBOX_PERSISTENCE_ERROR_CLAUSE`]
    /// until a write succeeds again.
    #[must_use]
    pub fn persistence_error(&self) -> Option<String> {
        self.persistence_error
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner)
            .clone()
    }

    /// One notice text with the degradation named while the journal's
    /// last write failed (the arrival, reminder, and withdrawal
    /// re-render sites share this decoration, so a re-rendered queued row
    /// never loses the clause its row was queued with).
    #[must_use]
    pub fn with_persistence_error_clause(&self, text: String) -> String {
        if self.persistence_error().is_some() {
            format!("{text} {INBOX_PERSISTENCE_ERROR_CLAUSE}")
        } else {
            text
        }
    }

    /// Append one message: durable journal first, then the store. The
    /// id is a fresh monotonic `inbox-<n>`.
    pub fn push(&self, notice: InboxNotice, arrived_at_ms: u64) -> InboxMessage {
        let mut state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        state.next_id += 1;
        let message = InboxMessage {
            id: format!("inbox-{}", state.next_id),
            class: notice.class.to_string(),
            arrived_at_ms,
            sender: notice.sender,
            text: notice.text,
            meta: notice.meta,
        };
        self.append_journal(
            &serde_json::to_value(InboxRecord::Message(message.clone())).unwrap_or(Value::Null),
        );
        state.messages.push(message.clone());
        message
    }

    /// Withdraw one bash completion: the kernel read the finished
    /// command's result through its handle (`bash.consumed`), so the
    /// message the collection already answered leaves the store (and
    /// the journal's pending set) instead of waiting for a `read`. Pids
    /// are reused, so the command disambiguates — the same pair the
    /// queued-row withdrawal matches. Journal first, then the store
    /// (the push/drain order): a crash between them never resurrects
    /// a collected message.
    pub fn withdraw_bash_completion(&self, pid: u32, command: &str) -> Option<InboxMessage> {
        let mut state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let position = state.messages.iter().position(|message| {
            message.class == INBOX_CLASS_BASH_DONE
                && message.meta.get("pid").and_then(Value::as_u64) == Some(u64::from(pid))
                && message.meta.get("command").and_then(Value::as_str) == Some(command)
        })?;
        let id = state.messages[position].id.clone();
        self.append_journal(
            &serde_json::to_value(InboxRecord::Withdrawn { id }).unwrap_or(Value::Null),
        );
        Some(state.messages.remove(position))
    }

    /// Read drains: the waiting messages return in arrival order and
    /// leave the store (and the journal's pending set).
    pub fn drain(&self) -> Vec<InboxMessage> {
        let mut state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        self.append_journal(&serde_json::to_value(InboxRecord::Drained).unwrap_or(Value::Null));
        std::mem::take(&mut state.messages)
    }

    /// A targeted read: only the messages matching the filter return
    /// (in arrival order) and leave the store; the rest stay waiting.
    /// The journal records the taken ids (`Read`), never the full
    /// `Drained` marker, so a restart keeps the untouched messages.
    pub fn drain_matching(&self, filter: &InboxReadFilter) -> Vec<InboxMessage> {
        if filter.is_empty() {
            return self.drain();
        }
        let mut state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let mut taken = Vec::new();
        let mut remaining = Vec::new();
        for message in std::mem::take(&mut state.messages) {
            if filter.matches(&message) {
                taken.push(message);
            } else {
                remaining.push(message);
            }
        }
        if !taken.is_empty() {
            let ids = taken
                .iter()
                .map(|message| message.id.clone())
                .collect::<Vec<_>>();
            self.append_journal(
                &serde_json::to_value(InboxRecord::Read { ids }).unwrap_or(Value::Null),
            );
        }
        state.messages = remaining;
        taken
    }

    /// Withdraw every waiting message of one class: the same journal-first,
    /// then-store order the drained reads use, with one `Withdrawn` record
    /// per removed id, so a restart keeps the withdrawal. Returns the
    /// removed messages in arrival order.
    pub fn withdraw_class(&self, class: &str) -> Vec<InboxMessage> {
        let mut state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let mut removed = Vec::new();
        let mut remaining = Vec::new();
        for message in std::mem::take(&mut state.messages) {
            if message.class == class {
                removed.push(message);
            } else {
                remaining.push(message);
            }
        }
        for message in &removed {
            self.append_journal(
                &serde_json::to_value(InboxRecord::Withdrawn {
                    id: message.id.clone(),
                })
                .unwrap_or(Value::Null),
            );
        }
        state.messages = remaining;
        removed
    }

    /// Withdraw one heartbeat job's waiting fires: the management hook's
    /// drop-queued withdrawal (pause/stop/delete/rewrite) must not leave a
    /// durable prompt for a job that no longer runs. Matches the
    /// `heartbeat` class and the job's id (the notice's sender); the same
    /// journal-first, then-store order the class withdrawal uses. Returns
    /// the removed messages in arrival order.
    pub fn withdraw_heartbeat(&self, job_id: &str) -> Vec<InboxMessage> {
        let mut state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let mut removed = Vec::new();
        let mut remaining = Vec::new();
        for message in std::mem::take(&mut state.messages) {
            if message.class == INBOX_CLASS_HEARTBEAT && message.sender.as_deref() == Some(job_id) {
                removed.push(message);
            } else {
                remaining.push(message);
            }
        }
        for message in &removed {
            self.append_journal(
                &serde_json::to_value(InboxRecord::Withdrawn {
                    id: message.id.clone(),
                })
                .unwrap_or(Value::Null),
            );
        }
        state.messages = remaining;
        removed
    }

    /// The waiting messages in arrival order: the wake-row refresh
    /// rebuilds an unknown recovered batch from them.
    #[must_use]
    pub fn waiting_messages(&self) -> Vec<InboxMessage> {
        let state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        state.messages.clone()
    }

    /// The waiting message ids: the wake-row refresh trims its covered
    /// batches against the live set.
    #[must_use]
    pub fn waiting_ids(&self) -> std::collections::BTreeSet<String> {
        let state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        state
            .messages
            .iter()
            .map(|message| message.id.clone())
            .collect()
    }

    /// The waiting count, its oldest arrival time, and the per-class
    /// breakdown.
    pub fn count(&self) -> (usize, Option<u64>, BTreeMap<String, u64>) {
        let state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let mut classes: BTreeMap<String, u64> = BTreeMap::new();
        for message in &state.messages {
            *classes.entry(message.class.clone()).or_default() += 1;
        }
        (
            state.messages.len(),
            state.messages.first().map(|message| message.arrived_at_ms),
            classes,
        )
    }

    fn append_journal(&self, record: &Value) {
        let Some(journal) = &self.journal else {
            return;
        };
        let line = serde_json::to_string(record).unwrap_or_default();
        let mut options = std::fs::OpenOptions::new();
        options.create(true).read(true).append(true);
        crate::platform::perms::set_private_mode(&mut options);
        let write = options.open(journal).and_then(|mut file| {
            use std::io::{Read as _, Seek as _, Write as _};
            let start = file.metadata().map(|meta| meta.len()).ok();
            // One record per line: the append must start on a fresh
            // line. A fragment left by an interrupted append (a
            // failed write, a crash, a failed compaction) would
            // otherwise concatenate with this record and replay
            // would drop both lines. The guard writes the missing
            // newline first, so the fragment stays a complete
            // (unparseable, skipped) line of its own.
            if start.is_some_and(|len| len > 0) {
                let mut last = [0u8; 1];
                let ends_clean = file
                    .seek(std::io::SeekFrom::End(-1))
                    .and_then(|_| file.read_exact(&mut last))
                    .is_ok()
                    && last[0] == b'\n';
                if !ends_clean {
                    file.write_all(b"\n")?;
                }
            }
            let written = file
                .write_all(line.as_bytes())
                .and_then(|()| file.write_all(b"\n"));
            if written.is_err() {
                // Drop this attempt's partial bytes: the failure
                // never extends the torn fragment it may have left.
                if let Some(start) = start {
                    let _ = file.set_len(start);
                }
            }
            written
        });
        // Journal failures degrade durability only: the in-process
        // surface stays truthful, and the error slot names the
        // degradation in the notices until a full rewrite re-persists
        // the pending set. A successful append never clears it: the
        // journal is append-only, so a later write does not persist the
        // records whose appends failed, and the clause must not vanish
        // while those unread rows can still be lost on restart.
        match write {
            Ok(()) => {}
            Err(error) => {
                eprintln!(
                    "bh-daemon: inbox journal append failed ({}): {error}",
                    journal.display()
                );
                *self
                    .persistence_error
                    .lock()
                    .unwrap_or_else(std::sync::PoisonError::into_inner) =
                    Some(format!("{}: {error}", journal.display()));
            }
        }
    }

    /// Rewrite the journal to the id counter and the pending messages
    /// (called at open, so drained history never outlives a restart
    /// and the counter never resets to zero on a drained restart).
    fn compact_journal(&self) {
        let Some(journal) = &self.journal else {
            return;
        };
        let state = self
            .state
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let mut lines = String::new();
        let counter = serde_json::to_value(InboxRecord::Counter {
            next_id: state.next_id,
        })
        .unwrap_or(Value::Null);
        lines.push_str(&serde_json::to_string(&counter).unwrap_or_default());
        lines.push('\n');
        for message in &state.messages {
            let record =
                serde_json::to_value(InboxRecord::Message(message.clone())).unwrap_or(Value::Null);
            lines.push_str(&serde_json::to_string(&record).unwrap_or_default());
            lines.push('\n');
        }
        // The rewrite replaces every pending record: it must be durable
        // before the rename can drop the old file on a crash, so this
        // call site opts into the atomic write's pre-rename fsync and
        // the post-rename directory sync.
        let rewrite = crate::settings::storage::atomic_write_with(
            journal,
            &lines,
            crate::settings::storage::AtomicWriteOptions { fsync: true },
        );
        match rewrite {
            Ok(()) => {
                // The rewrite re-persisted every pending message: the
                // degradation epoch is over (the only append-only-safe
                // clear).
                *self
                    .persistence_error
                    .lock()
                    .unwrap_or_else(std::sync::PoisonError::into_inner) = None;
            }
            Err(error) => {
                eprintln!(
                    "bh-daemon: inbox journal compaction failed ({}): {error}",
                    journal.display()
                );
                *self
                    .persistence_error
                    .lock()
                    .unwrap_or_else(std::sync::PoisonError::into_inner) =
                    Some(format!("{}: {error}", journal.display()));
            }
        }
    }
}

/// Replay one journal: apply every complete record in order. A torn
/// tail (a crash mid-append) degrades to the records that parse — the
/// compacted rewrite that follows drops the fragment. A journal that
/// cannot be read at all returns unreadable so the open never compacts
/// over it. Returns the pending messages, the id counter's high-water
/// mark, and whether the journal was readable.
fn replay_journal(journal: &Path) -> (Vec<InboxMessage>, u64, bool) {
    let bytes = match std::fs::read(journal) {
        Ok(bytes) => bytes,
        // A missing journal starts fresh; the open's compaction
        // creates it. Any other read failure starts memory-only and
        // keeps the journal untouched, like the write failures below.
        Err(error) if error.kind() != std::io::ErrorKind::NotFound => {
            eprintln!(
                "bh-daemon: inbox journal read failed ({}): {error}",
                journal.display()
            );
            return (Vec::new(), 0, false);
        }
        Err(_) => return (Vec::new(), 0, true),
    };
    let mut messages = Vec::new();
    let mut next_id = 0;
    for line in bytes.split(|byte| *byte == b'\n') {
        let Ok(line) = std::str::from_utf8(line) else {
            continue;
        };
        let Ok(record) = serde_json::from_str::<InboxRecord>(line.trim()) else {
            continue;
        };
        match record {
            InboxRecord::Message(message) => {
                next_id = next_id.max(
                    message
                        .id
                        .rsplit('-')
                        .next()
                        .and_then(|id| id.parse().ok())
                        .unwrap_or(next_id),
                );
                messages.push(message);
            }
            InboxRecord::Drained => messages.clear(),
            InboxRecord::Withdrawn { id } => {
                messages.retain(|message| message.id != id);
            }
            InboxRecord::Read { ids } => {
                messages.retain(|message| !ids.contains(&message.id));
            }
            InboxRecord::Counter { next_id: high } => next_id = next_id.max(high),
        }
    }
    (messages, next_id, true)
}

/// UTC `HH:MM` of one epoch-ms timestamp (the notice time signature).
#[must_use]
pub fn utc_hh_mm(ms: u64) -> String {
    let seconds_of_day = (ms / 1000) % 86_400;
    format!(
        "{:02}:{:02}",
        seconds_of_day / 3600,
        (seconds_of_day % 3600) / 60
    )
}

/// The arrival notice for one batch of messages: the short steering row
/// that replaces the notices' full rows. One count row per batch: a
/// single arrival names its class ("1 new bash-done message"), a same
/// class burst its count ("3 new bash-done messages"), a mixed burst
/// the per-class breakdown ("3 new messages (2 bash-done, 1
/// child-exited)"). The signature is the latest arrival's time; a
/// wider batch carries the arrival window.
#[must_use]
pub fn arrival_notice(batch: &[InboxMessage], total_waiting: usize) -> (String, String) {
    let Some(last) = batch.last() else {
        return (String::new(), String::new());
    };
    let signature = utc_hh_mm(last.arrived_at_ms);
    let mut classes: Vec<(&str, u64)> = Vec::new();
    for message in batch {
        match classes
            .iter_mut()
            .find(|(class, _)| class == &message.class.as_str())
        {
            Some((_, count)) => *count += 1,
            None => classes.push((&message.class, 1)),
        }
    }
    let count = batch.len();
    let summary = if count == 1 {
        format!("1 new message ({})", last.class)
    } else if classes.len() == 1 {
        format!("{count} new {} messages", classes[0].0)
    } else {
        let breakdown = classes
            .iter()
            .map(|(class, class_count)| format!("{class_count} {class}"))
            .collect::<Vec<_>>()
            .join(", ");
        format!("{count} new messages ({breakdown})")
    };
    let window = if count == 1 {
        signature
    } else {
        format!("{}-{}", utc_hh_mm(batch[0].arrived_at_ms), signature)
    };
    (
        format!("Inbox: {summary}"),
        format!("[inbox {window} UTC] {summary}; {total_waiting} unread. rlm.inbox.read()"),
    )
}

/// The periodic reminder text while the inbox stays unread: a minimal
/// count-only nudge (the oldest-wait detail stays on `count()`).
#[must_use]
pub fn reminder_notice(count: usize) -> String {
    let noun = if count == 1 { "message" } else { "messages" };
    format!("[inbox reminder] {count} {noun} still waiting — rlm.inbox.read()")
}

// The notice rows' wire vocabulary — the customType, the notice-class
// words, and the sender identity — lives in `bh_types::inbox_notice`: ONE
// definition the daemon's queue lanes and the TUI's decode import too
// (the TUI cannot import the session engine, so a twin constant would
// drift silently); this module keeps only its own private use.
use bh_types::inbox_notice::{INBOX_NOTICE_CUSTOM_TYPE, INBOX_NOTICE_SENDER};

/// The `role: "custom"` inbox-notice row one queued notice delivers as,
/// mirroring `create_agent_session_message_row`: `content` IS the notice
/// text, so the turn's model context stays byte-identical to the
/// plain-prompt delivery, while the details carry the inbox-system sender
/// and the notice class for the transcript's own row class.
#[must_use]
pub fn create_inbox_notice_row(text: &str, class: &str, timestamp: u64) -> Value {
    json!({
        "role": "custom",
        "customType": INBOX_NOTICE_CUSTOM_TYPE,
        "content": text,
        "display": true,
        "details": {
            "sender": INBOX_NOTICE_SENDER,
            "class": class,
        },
        "timestamp": timestamp,
    })
}

/// Register the `rlm.inbox.read`/`rlm.inbox.count` host handlers over
/// one session's store. `read` drains and returns the waiting messages
/// (an optional `{sender, class, sinceMs, beforeMs}` filter narrows the
/// drain) and then runs the daemon's `read_hook`, so the queued wake
/// rows can retract or re-render over what is left; `count` returns the
/// count, the oldest arrival, and the per-class breakdown.
pub fn register_inbox_host_handlers(inbox: &Arc<SessionInbox>, handlers: &mut HostRequestHandlers) {
    let read_inbox = Arc::clone(inbox);
    handlers.register(
        INBOX_READ_REQUEST_TYPE,
        host_handler(move |payload| {
            let inbox = Arc::clone(&read_inbox);
            Box::pin(async move {
                // The host-request envelope routes on its `type` key and the
                // kernel manager hands the handler the whole request object,
                // so the transport's routing key rides beside the filter
                // fields; it is never filter data (the runtime puts the
                // request type last, so a caller-supplied `type` was already
                // overwritten before the wire).
                let mut data = payload.data;
                if let Some(fields) = data.as_object_mut() {
                    fields.remove("type");
                }
                let filter: InboxReadFilter = if data.is_null() {
                    InboxReadFilter::default()
                } else {
                    serde_json::from_value(data)?
                };
                let messages = inbox.drain_matching(&filter);
                let drained_count = messages.len();
                if let Some(hook) = inbox.read_hook() {
                    hook(&inbox);
                }
                Ok(json!({ "messages": messages, "drainedCount": drained_count }))
            })
        }),
    );
    let count_inbox = Arc::clone(inbox);
    handlers.register(
        INBOX_COUNT_REQUEST_TYPE,
        host_handler(move |_payload| {
            let inbox = Arc::clone(&count_inbox);
            Box::pin(async move {
                let (count, oldest_arrived_at_ms, classes) = inbox.count();
                Ok(json!({
                    "count": count,
                    "oldestArrivedAtMs": oldest_arrived_at_ms,
                    "classes": classes,
                }))
            })
        }),
    );
}

#[cfg(test)]
mod tests;
