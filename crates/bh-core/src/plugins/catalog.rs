//! Plugin discovery and the model listing the registry merges into the catalog.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::{Arc, Mutex, PoisonError};
use std::time::{Duration, Instant, SystemTime};

use bh_types::ai::{Model, ModelCost, ModelInput};
use serde::Deserialize;

use super::{plugin_python, PLUGIN_PROVIDER};

const LIST_TIMEOUT: Duration = Duration::from_secs(10);

/// Router models declared by plugin files, plus the files that failed to load.
#[derive(Debug, Clone, Default)]
pub struct PluginListing {
    pub models: Vec<Model>,
    pub errors: Vec<String>,
}

#[derive(Deserialize)]
struct Listing {
    models: Vec<ListedModel>,
    errors: Vec<ListedError>,
}

#[derive(Deserialize)]
struct ListedError {
    plugin: String,
    message: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
pub(super) struct ListedModel {
    id: String,
    name: String,
    context_window: u64,
    max_tokens: u64,
    reasoning: bool,
    input: Vec<String>,
}

#[cfg(test)]
impl ListedModel {
    pub(super) fn for_test(id: &str, context_window: u64) -> Self {
        Self {
            id: id.to_string(),
            name: id.to_string(),
            context_window,
            max_tokens: 100,
            reasoning: false,
            input: vec!["text".to_string()],
        }
    }
}

pub(super) type Fingerprint = Vec<(PathBuf, SystemTime, u64)>;

static PROJECT_DIRS: Mutex<Vec<PathBuf>> = Mutex::new(Vec::new());
type ListingCache = HashMap<Vec<PathBuf>, (Fingerprint, Arc<PluginListing>)>;
static LISTINGS: Mutex<Option<ListingCache>> = Mutex::new(None);

/// Make a session's project plugins visible to every registry in this process.
pub fn register_project_dir(cwd: &Path) {
    let dir = cwd.join(".beehive").join("plugins");
    let mut dirs = PROJECT_DIRS.lock().unwrap_or_else(PoisonError::into_inner);
    if !dirs.contains(&dir) {
        dirs.push(dir);
    }
}

/// Plugin directories in precedence order (later wins on a duplicate model id): the agent
/// directory's `plugins/`, then the project's.
#[must_use]
pub fn plugin_dirs(project_cwd: Option<&Path>) -> Vec<PathBuf> {
    let mut dirs = vec![bh_types::platform::agent_dir()
        .unwrap_or_else(|| PathBuf::from("/"))
        .join("plugins")];
    if let Some(cwd) = project_cwd {
        dirs.push(cwd.join(".beehive").join("plugins"));
    }
    dirs
}

pub(super) fn fingerprint(dirs: &[PathBuf]) -> Fingerprint {
    let mut files = Vec::new();
    for dir in dirs {
        let Ok(entries) = std::fs::read_dir(dir) else {
            continue;
        };
        for entry in entries.flatten() {
            let path = entry.path();
            if path.extension().and_then(|ext| ext.to_str()) != Some("py") {
                continue;
            }
            if let Ok(meta) = entry.metadata() {
                files.push((
                    path,
                    meta.modified().unwrap_or(SystemTime::UNIX_EPOCH),
                    meta.len(),
                ));
            }
        }
    }
    files.sort();
    files
}

fn run_listing(
    python: &Path,
    dirs: &[PathBuf],
    env: &[(String, String)],
) -> Result<Listing, String> {
    let mut command = Command::new(python);
    command.envs(env.iter().map(|(key, value)| (key, value)));
    command.args(["-m", "beehive_plugin.host", "list"]);
    for dir in dirs {
        command.arg("--dir").arg(dir);
    }
    let out = run_with_timeout(command, LIST_TIMEOUT)?;
    serde_json::from_str(&out).map_err(|error| format!("unreadable plugin listing: {error}"))
}

/// Run a short-lived plugin-host command and return its stdout; a hung plugin is killed after
/// `timeout`.
pub(super) fn run_with_timeout(mut command: Command, timeout: Duration) -> Result<String, String> {
    let mut child = command
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|error| {
            format!(
                "cannot start {}: {error}",
                command.get_program().to_string_lossy()
            )
        })?;
    let stdout = child.stdout.take().expect("piped stdout");
    let stderr = child.stderr.take().expect("piped stderr");
    let reader = std::thread::spawn(move || {
        let mut out = String::new();
        std::io::Read::read_to_string(&mut { stdout }, &mut out).map(|_| out)
    });
    let error_reader = std::thread::spawn(move || {
        let mut err = String::new();
        let _ = std::io::Read::read_to_string(&mut { stderr }, &mut err);
        err
    });
    let started = Instant::now();
    let status = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) if started.elapsed() < timeout => {
                std::thread::sleep(Duration::from_millis(10));
            }
            Ok(None) => {
                let _ = child.kill();
                let _ = child.wait();
                return Err(format!(
                    "plugin host took longer than {}s",
                    timeout.as_secs()
                ));
            }
            Err(error) => return Err(error.to_string()),
        }
    };
    let out = reader
        .join()
        .map_err(|_| "plugin host reader panicked".to_string())?
        .map_err(|error| error.to_string())?;
    if !status.success() {
        let stderr = error_reader.join().unwrap_or_default();
        let last = stderr.lines().last().unwrap_or("no error output");
        return Err(format!(
            "`python -m beehive_plugin.host` failed ({status}): {last}; the kernel venv needs a current beehive-runtime"
        ));
    }
    Ok(out)
}

pub(super) fn model_of(listed: ListedModel) -> Model {
    let zero = ModelCost {
        input: 0.0.into(),
        output: 0.0.into(),
        cache_read: 0.0.into(),
        cache_write: 0.0.into(),
    };
    let input = listed
        .input
        .iter()
        .filter_map(|kind| match kind.as_str() {
            "text" => Some(ModelInput::Text),
            "image" => Some(ModelInput::Image),
            _ => None,
        })
        .collect();
    Model {
        id: listed.id,
        name: listed.name,
        api: "plugin-router".to_string(),
        provider: PLUGIN_PROVIDER.to_string(),
        base_url: String::new(),
        reasoning: listed.reasoning,
        thinking_level_map: None,
        input,
        cost: zero,
        context_window: listed.context_window,
        max_tokens: listed.max_tokens,
        max_tokens_explicit: true,
        featured: None,
        headers: None,
        compat: None,
    }
}

fn list_models(python: &Path, dirs: &[PathBuf], env: &[(String, String)]) -> PluginListing {
    match run_listing(python, dirs, env) {
        Ok(listing) => PluginListing {
            models: listing.models.into_iter().map(model_of).collect(),
            errors: listing
                .errors
                .into_iter()
                .map(|error| format!("plugin {}: {}", error.plugin, error.message))
                .collect(),
        },
        Err(error) => PluginListing {
            models: Vec::new(),
            errors: vec![format!("plugins could not be listed: {error}")],
        },
    }
}

/// Router models of the global plugins and every registered project's plugins. The result is
/// cached until a plugin file changes; a process with no plugin files never starts Python.
#[must_use]
pub fn router_models() -> Arc<PluginListing> {
    let mut dirs = plugin_dirs(None);
    dirs.extend(
        PROJECT_DIRS
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .iter()
            .cloned(),
    );
    let current = fingerprint(&dirs);
    if current.is_empty() {
        return Arc::default();
    }
    let mut cache = LISTINGS.lock().unwrap_or_else(PoisonError::into_inner);
    let cache = cache.get_or_insert_with(HashMap::new);
    if let Some((seen, listing)) = cache.get(&dirs) {
        if *seen == current {
            return Arc::clone(listing);
        }
    }
    let listing = Arc::new(list_models(&plugin_python(), &dirs, &[]));
    cache.insert(dirs, (current, Arc::clone(&listing)));
    listing
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A plugin file becomes a `plugin/<id>` model with its declared limits; a broken file is
    /// reported without hiding the working one.
    #[test]
    fn listing_turns_plugin_files_into_models_and_reports_broken_ones() {
        let (python, env) = crate::plugins::test_python();
        let dir = tempfile::tempdir().expect("temp dir");
        std::fs::write(
            dir.path().join("good.py"),
            "from beehive_plugin import router_model\n@router_model(id='smart', name='Smart', context_window=400_000, max_tokens=64_000, input=['text'])\ndef route(ctx):\n    return 'a/b'\n",
        )
        .unwrap();
        std::fs::write(dir.path().join("bad.py"), "raise ValueError('boom')\n").unwrap();
        let listing = list_models(&python, &[dir.path().to_path_buf()], &env);
        let model = listing.models.first().expect("one model").clone();
        assert_eq!(
            (
                model.provider.as_str(),
                model.id.as_str(),
                model.name.as_str(),
                model.context_window,
                model.max_tokens,
                model.input,
            ),
            (
                "plugin",
                "smart",
                "Smart",
                400_000,
                64_000,
                vec![ModelInput::Text]
            )
        );
        assert_eq!(listing.models.len(), 1);
        assert_eq!(
            listing.errors,
            vec![format!(
                "plugin {}: ValueError: boom",
                dir.path().join("bad.py").display()
            )]
        );
    }
}
