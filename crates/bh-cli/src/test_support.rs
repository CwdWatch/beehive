//! Shared fixtures for the crate's session tests.

/// Install the release default plugin `plugins/<name>.py` as a project plugin of `cwd`, with
/// plugin Python pointed at the dev checkout.
pub(crate) fn install_default_plugin(cwd: &std::path::Path, name: &str) {
    let sources = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../beehive-runtime/src")
        .canonicalize()
        .expect("dev checkout beehive-runtime sources");
    std::env::set_var("PYTHONPATH", sources);
    std::env::set_var("BEEHIVE_PLUGIN_PYTHON", "/usr/bin/python3");
    let plugins = cwd.join(".beehive").join("plugins");
    std::fs::create_dir_all(&plugins).unwrap();
    let source = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../plugins")
        .join(format!("{name}.py"));
    std::fs::copy(source, plugins.join(format!("{name}.py"))).unwrap();
}
