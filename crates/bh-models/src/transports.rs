//! The compiled transport table.
//! `bh_ai::models_generated` is the hand-maintained table of transports
//! the client implements; it only changes with a client release — the
//! catalog can select among these but never introduce one.

use std::sync::LazyLock;

use crate::Model;

/// The compiled catalog, shared as one immutable list (TS `installedModels`).
#[must_use]
pub fn compiled_models() -> &'static [Model] {
    static COMPILED: LazyLock<Vec<Model>> = LazyLock::new(|| {
        let mut models: Vec<Model> = bh_ai::models_generated::get_providers()
            .into_iter()
            .flat_map(bh_ai::models_generated::get_models)
            .cloned()
            .collect();
        models.shrink_to_fit();
        models
    });
    &COMPILED
}
