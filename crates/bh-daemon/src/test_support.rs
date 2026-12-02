//! Test-only shared state: one crate-wide lock for the process env.

/// Process-wide env reads and writes (the telemetry override vars, the
/// live-kernel abort test's kernel vars) serialize through one lock across
/// the crate's test modules: parallel test threads in the same binary
/// otherwise race the process env. The supervisor tests' scrub guard,
/// `agent_engine`'s `telemetry_opt_in`, and the abort tests'
/// `KernelEnvOverride` hold this lock through their restores.
#[cfg(test)]
pub(crate) static TELEMETRY_ENV_MUTEX: std::sync::Mutex<()> = std::sync::Mutex::new(());

/// Write a harness store holding one factory spec per id (plus a memory, which never counts as a
/// spec) — the on-disk shape the kernel's harness writes.
#[cfg(test)]
pub(crate) fn write_factory_specs(harness_dir: &std::path::Path, ids: &[&str]) {
    let entry = |id: &str, kind: &str| {
        serde_json::json!({
            "id": id, "kind": kind, "title": id, "content": "", "path": "general",
            "reference": {}, "arguments": {}, "metadata": {}, "source": "agent",
            "created_at": "2026-10-16T00:00:00Z", "updated_at": "2026-10-16T00:00:00Z",
            "version": 1,
        })
    };
    let factory: serde_json::Map<String, serde_json::Value> = ids
        .iter()
        .map(|id| ((*id).to_string(), entry(id, "factory")))
        .collect();
    std::fs::create_dir_all(harness_dir).unwrap();
    std::fs::write(
        bh_core::refinement::get_harness_state_path(harness_dir),
        serde_json::json!({
            "schema": 1,
            "entries": { "factory": factory, "memory": { "m": entry("m", "memory") } },
            "refinements": [],
        })
        .to_string(),
    )
    .unwrap();
}

/// Hold a real file read behind a FIFO until another future on the same
/// current-thread runtime releases it. A bounded rescue makes the synchronous
/// regression fail without hanging the process; restore the file before asserting.
#[cfg(test)]
pub(crate) async fn assert_async_file_read<T>(
    path: &std::path::Path,
    read: impl std::future::Future<Output = T>,
) -> T {
    let raw = std::fs::read(path).expect("original state");
    std::fs::remove_file(path).expect("replace state with FIFO");
    assert!(std::process::Command::new("mkfifo")
        .arg(path)
        .status()
        .expect("mkfifo")
        .success());
    let (opened_tx, opened_rx) = tokio::sync::oneshot::channel();
    let (release_tx, release_rx) = std::sync::mpsc::channel();
    let fifo_path = path.to_path_buf();
    let fifo_raw = raw.clone();
    let writer = std::thread::spawn(move || {
        use std::io::Write;
        let mut file = std::fs::OpenOptions::new()
            .write(true)
            .open(fifo_path)
            .expect("FIFO writer");
        opened_tx.send(()).expect("reader opened");
        let responsive = release_rx
            .recv_timeout(std::time::Duration::from_secs(5))
            .is_ok();
        file.write_all(&fifo_raw).expect("release file read");
        responsive
    });
    let (result, ()) = tokio::join!(read, async {
        opened_rx.await.expect("storage read started");
        let _ = release_tx.send(());
    });
    let responsive = writer.join().expect("FIFO writer");
    std::fs::remove_file(path).expect("remove FIFO");
    std::fs::write(path, raw).expect("restore state");
    assert!(
        responsive,
        "the storage read must not block the async executor"
    );
    result
}

/// Serve a real file through a FIFO and count how often it is read: every read receives the
/// original bytes. A read after the first is served only once `finish` stays silent for a
/// bounded window, so an extra read is counted instead of hanging the process.
#[cfg(test)]
pub(crate) struct FileReadCounter {
    path: std::path::PathBuf,
    raw: Vec<u8>,
    done: std::sync::mpsc::Sender<()>,
    server: std::thread::JoinHandle<usize>,
}

#[cfg(test)]
pub(crate) fn count_file_reads(path: &std::path::Path) -> FileReadCounter {
    let raw = std::fs::read(path).expect("original file");
    std::fs::remove_file(path).expect("replace file with FIFO");
    assert!(std::process::Command::new("mkfifo")
        .arg(path)
        .status()
        .expect("mkfifo")
        .success());
    let (done, done_rx) = std::sync::mpsc::channel();
    let fifo_path = path.to_path_buf();
    let fifo_raw = raw.clone();
    let server = std::thread::spawn(move || {
        use std::io::Write;
        let mut reads = 0;
        loop {
            let mut file = std::fs::OpenOptions::new()
                .write(true)
                .open(&fifo_path)
                .expect("FIFO writer");
            if done_rx.try_recv().is_ok() {
                return reads;
            }
            file.write_all(&fifo_raw).expect("serve file read");
            drop(file);
            reads += 1;
            if done_rx
                .recv_timeout(std::time::Duration::from_secs(2))
                .is_ok()
            {
                return reads;
            }
        }
    });
    FileReadCounter {
        path: path.to_path_buf(),
        raw,
        done,
        server,
    }
}

#[cfg(test)]
impl FileReadCounter {
    /// Stop serving, restore the file, and return how many reads it served.
    pub(crate) fn finish(self) -> usize {
        self.done.send(()).expect("FIFO server running");
        let unblock = std::fs::OpenOptions::new()
            .read(true)
            .write(true)
            .open(&self.path)
            .expect("FIFO unblock");
        let reads = self.server.join().expect("FIFO server");
        drop(unblock);
        std::fs::remove_file(&self.path).expect("remove FIFO");
        std::fs::write(&self.path, self.raw).expect("restore file");
        reads
    }
}

/// Scoped process-env overrides for the live-kernel tests: applied on
/// construction, restored on drop, under the crate-wide env lock.
#[cfg(test)]
pub(crate) struct KernelEnvOverride {
    saved: Vec<(String, Option<String>)>,
    _env_lock: std::sync::MutexGuard<'static, ()>,
}

#[cfg(test)]
impl KernelEnvOverride {
    pub(crate) fn apply(pairs: &[(&str, Option<String>)]) -> Self {
        let env_lock = TELEMETRY_ENV_MUTEX
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        let saved = pairs
            .iter()
            .map(|(key, _)| ((*key).to_string(), std::env::var(key).ok()))
            .collect();
        for (key, value) in pairs {
            match value {
                Some(value) => std::env::set_var(key, value),
                None => std::env::remove_var(key),
            }
        }
        KernelEnvOverride {
            saved,
            _env_lock: env_lock,
        }
    }
}

#[cfg(test)]
impl Drop for KernelEnvOverride {
    fn drop(&mut self) {
        for (key, value) in &self.saved {
            match value {
                Some(value) => std::env::set_var(key, value),
                None => std::env::remove_var(key),
            }
        }
    }
}

/// The process's `HOME` before [`use_plugin_python`] swaps in an empty one.
#[cfg(test)]
static REAL_HOME: std::sync::LazyLock<Option<std::ffi::OsString>> =
    std::sync::LazyLock::new(|| std::env::var_os("HOME"));

/// The kernel python for the live-kernel tests (skipped without one).
#[cfg(test)]
pub(crate) fn live_kernel_python() -> Option<std::path::PathBuf> {
    let candidate = std::path::PathBuf::from(REAL_HOME.as_ref().map_or_else(
        || "/home/ubuntu/.beehive/kernel-venv/bin/python".to_string(),
        |home| format!("{}/.beehive/kernel-venv/bin/python", home.to_string_lossy()),
    ));
    if candidate.exists() {
        return Some(candidate);
    }
    eprintln!("kernel python {candidate:?} not found; skipping live kernel test");
    None
}

/// Install a release default plugin (`plugins/<name>.py`) as a project plugin of `cwd`, with
/// plugin Python pointed at the dev checkout.
#[cfg(test)]
pub(crate) fn install_default_plugin(cwd: &std::path::Path, name: &str) {
    use_plugin_python();
    let plugins = cwd.join(".beehive").join("plugins");
    std::fs::create_dir_all(&plugins).unwrap();
    let source = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../plugins")
        .join(format!("{name}.py"));
    std::fs::copy(source, plugins.join(format!("{name}.py"))).unwrap();
}

/// Point plugin Python at the dev checkout: `beehive_plugin` on `PYTHONPATH`, system `python3`
/// as the interpreter. `HOME` becomes an empty directory, so the developer's own
/// `~/.beehive/plugins` never joins the project plugins under test.
#[cfg(test)]
pub(crate) fn use_plugin_python() {
    static EMPTY_HOME: std::sync::OnceLock<tempfile::TempDir> = std::sync::OnceLock::new();
    std::sync::LazyLock::force(&REAL_HOME);
    let home = EMPTY_HOME.get_or_init(|| tempfile::TempDir::new().expect("empty home"));
    std::env::set_var("HOME", home.path());
    let sources = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../beehive-runtime/src")
        .canonicalize()
        .expect("dev checkout beehive-runtime sources");
    std::env::set_var("PYTHONPATH", sources);
    std::env::set_var("BEEHIVE_PLUGIN_PYTHON", "/usr/bin/python3");
}
