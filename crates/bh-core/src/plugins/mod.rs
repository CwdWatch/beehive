//! Python plugins that change harness behavior. The first plugin kind is the router model: a
//! plugin declares a selectable model (`plugin/<id>`) and decides per dispatched turn which
//! real model serves it.
//!
//! Plugin files live in `~/.beehive/plugins/*.py` and `<project>/.beehive/plugins/*.py`. They
//! run in one host process per session ([`PluginHost`]) with the kernel venv's Python; the
//! catalog listing ([`router_models`]) asks a short-lived host once per plugin-file change.

mod catalog;
mod host;
mod policy;
mod route;
mod usage;

pub use catalog::{plugin_dirs, register_project_dir, router_models, PluginListing};
pub use host::{
    PluginHost, PluginRouteError, RouteRequest, RouteSession, RouteTurn, ROUTE_TIMEOUT,
};
pub use policy::{
    CompactionPolicy, PolicySource, ProviderBlockDelivery, ProviderRejectionPolicy, SessionPolicies,
};
pub use route::{resolve_route, RouteTurnFacts};
pub use usage::{PlanUsage, PlanUsageSource};

/// Provider id of every plugin-declared model; the selector is `plugin/<id>`.
pub const PLUGIN_PROVIDER: &str = "plugin";

/// Interpreter that runs plugins: the `BEEHIVE_KERNEL_PYTHON` override, else the kernel venv's.
pub(crate) fn plugin_python() -> std::path::PathBuf {
    match std::env::var("BEEHIVE_KERNEL_PYTHON") {
        Ok(python) if !python.is_empty() => python.into(),
        _ => crate::kernel::bootstrap::kernel_venv_python(
            &crate::kernel::bootstrap::kernel_venv_dir(),
        ),
    }
}

/// The interpreter and environment plugin tests run the host with: the dev checkout's runtime
/// sources on `PYTHONPATH`.
#[cfg(test)]
pub(crate) fn test_python() -> (std::path::PathBuf, Vec<(String, String)>) {
    let sources = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../beehive-runtime/src")
        .canonicalize()
        .expect("dev checkout beehive-runtime sources");
    let python = ["/usr/bin/python3", "/usr/local/bin/python3"]
        .into_iter()
        .map(std::path::PathBuf::from)
        .find(|path| path.is_file())
        .expect("python3 for plugin tests");
    (
        python,
        vec![(
            "PYTHONPATH".to_string(),
            sources.to_string_lossy().into_owned(),
        )],
    )
}

/// A small model for tests that need a model but not a provider.
#[cfg(test)]
pub(crate) fn test_model() -> bh_types::ai::Model {
    catalog::model_of(catalog::ListedModel::for_test("m", 1000))
}
