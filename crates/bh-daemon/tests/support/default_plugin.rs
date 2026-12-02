//! The release default plugins (`plugins/<name>.py`) for e2e daemons: proactive
//! auto-compaction runs as a project plugin, so a test that expects a threshold
//! compaction installs it into its project and points plugin Python at the
//! dev checkout.

use std::path::Path;

/// Install `plugins/<name>.py` as a project plugin of `cwd`.
pub fn install(cwd: &Path, name: &str) {
    let plugins = cwd.join(".beehive").join("plugins");
    std::fs::create_dir_all(&plugins).expect("project plugin dir");
    let source = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../plugins")
        .join(format!("{name}.py"));
    std::fs::copy(source, plugins.join(format!("{name}.py"))).expect("copy default plugin");
}

/// The environment that lets plugin Python import `beehive_plugin` from the dev
/// checkout with the system interpreter.
pub fn python_env() -> [(&'static str, std::ffi::OsString); 2] {
    let sources = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../beehive-runtime/src")
        .canonicalize()
        .expect("dev checkout beehive-runtime sources");
    [
        ("PYTHONPATH", sources.into_os_string()),
        ("BEEHIVE_PLUGIN_PYTHON", "/usr/bin/python3".into()),
    ]
}
