//! The routing decision shared by the daemon worker and the headless engine: ask the router
//! plugin, validate its answer against the selectable models, and clamp the target to the
//! router's declared limits.

use bh_types::ai::{
    clamp_thinking_level, supports_fast_mode, Model, ModelThinkingLevel, ServiceTier,
};

use super::{PlanUsageSource, PluginHost, RouteRequest, RouteSession, RouteTurn};
use crate::models::ResolvedImageModel;

/// What the session knows about the turn being routed.
pub struct RouteTurnFacts {
    pub session: RouteSession,
    pub turn: RouteTurn,
    pub thinking_level: ModelThinkingLevel,
    pub service_tier: Option<ServiceTier>,
}

/// The model that serves the turn `router` was asked to route.
///
/// `available` are the selectable non-router models. The target's context window and max tokens
/// are lowered to the router's declared limits when those are smaller.
///
/// # Errors
///
/// The plugin failed ([`super::PluginRouteError`]'s text), or it chose a model outside
/// `available`.
pub async fn resolve_route(
    host: &PluginHost,
    usage: &PlanUsageSource,
    router: &Model,
    available: &[&Model],
    turn: RouteTurnFacts,
) -> Result<ResolvedImageModel, String> {
    let RouteTurnFacts {
        session,
        turn,
        thinking_level,
        service_tier,
    } = turn;
    let request = RouteRequest {
        model: router.id.clone(),
        session,
        turn,
        available: available
            .iter()
            .map(|model| format!("{}/{}", model.provider, model.id))
            .collect(),
    };
    let chosen = host
        .route(&request, usage)
        .await
        .map_err(|error| error.to_string())?;
    let target = available
        .iter()
        .find(|model| format!("{}/{}", model.provider, model.id) == chosen)
        .ok_or_else(|| {
            format!(
                "router model plugin/{} chose \"{chosen}\", which is not an available model",
                router.id
            )
        })?;
    let mut model = (*target).clone();
    model.context_window = model.context_window.min(router.context_window);
    model.max_tokens = model.max_tokens.min(router.max_tokens);
    Ok(ResolvedImageModel {
        thinking_level: clamp_thinking_level(&model, thinking_level),
        service_tier: match service_tier {
            Some(ServiceTier::Priority) if !supports_fast_mode(&model) => {
                Some(ServiceTier::Default)
            }
            other => other,
        },
        model,
    })
}
