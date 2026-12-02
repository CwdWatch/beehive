//! Router-model plugins: when the session model is a `plugin/<id>` router, the plugin decides
//! once per dispatched turn which real model serves it. The decision arms the same per-episode
//! serving route image routing uses ([`crate::image_route::ImageRoute`]): the router keeps
//! identifying the session while the target serves every model call of the turn, compaction
//! included.

use bh_core::plugins::{PluginHost, RouteRequest, RouteSession, RouteTurn, PLUGIN_PROVIDER};

use crate::agent_engine::AgentSessionEngine;

impl AgentSessionEngine {
    /// Route this dispatched turn when the session model is a router plugin. Returns whether a
    /// route was armed; `Err` fails the turn with the plugin's error (there is no fallback).
    pub(crate) fn arm_plugin_turn_route(
        &self,
        carries_images: bool,
        prompt_chars: usize,
    ) -> Result<bool, String> {
        let Ok(router) = self.resolve_model() else {
            return Ok(false);
        };
        if router.provider != PLUGIN_PROVIDER {
            return Ok(false);
        }
        let outcome = self.route_with_plugin(&router, carries_images, prompt_chars);
        self.model_refusal_telemetry.note_plugin_router(
            outcome
                .as_ref()
                .ok()
                .map(|resolved| format!("{}/{}", resolved.model.provider, resolved.model.id))
                .as_deref(),
            &self.cwd(),
        );
        let resolved = outcome?;
        *self
            .plugin_last_target
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner) = Some(resolved.model.clone());
        let _reload_serialized = self
            .reload_lock
            .lock()
            .unwrap_or_else(std::sync::PoisonError::into_inner);
        self.publish_route(Some(resolved), "plugin_route")?;
        Ok(true)
    }

    fn route_with_plugin(
        &self,
        router: &bh_types::ai::Model,
        carries_images: bool,
        prompt_chars: usize,
    ) -> Result<bh_core::models::ResolvedImageModel, String> {
        let auth = bh_core::auth::AuthStorage::create(&self.config.agent_dir);
        let registry =
            bh_core::models::ModelRegistry::create(auth, self.config.agent_dir.join("models.json"));
        let policy = self.model_selection_policy();
        let available: Vec<&bh_types::ai::Model> = registry
            .get_available()
            .into_iter()
            .filter(|model| model.provider != PLUGIN_PROVIDER && policy.allows_model(model))
            .collect();
        let request = RouteRequest {
            model: router.id.clone(),
            session: self.route_session(),
            turn: RouteTurn {
                estimated_input_tokens: self.context_tokens() + (prompt_chars as u64) / 4,
                has_images: carries_images,
            },
            available: available
                .iter()
                .map(|model| format!("{}/{}", model.provider, model.id))
                .collect(),
        };
        let host = self
            .plugin_host
            .get_or_init(|| PluginHost::new(Some(&self.cwd())));
        let usage = bh_core::plugins::PlanUsageSource::new(self.config.agent_dir.clone());
        let chosen = self
            .runtime
            .block_on(host.route(&request, &usage))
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
        // The router's declared limits bound what the target is asked for.
        model.context_window = model.context_window.min(router.context_window);
        model.max_tokens = model.max_tokens.min(router.max_tokens);
        let tier = *self.service_tier.read().expect("service tier lock");
        Ok(bh_core::models::ResolvedImageModel {
            thinking_level: bh_types::ai::clamp_thinking_level(&model, self.effective_thinking()),
            service_tier: match tier {
                Some(bh_types::ai::ServiceTier::Priority)
                    if !bh_types::ai::supports_fast_mode(&model) =>
                {
                    Some(bh_types::ai::ServiceTier::Default)
                }
                other => other,
            },
            model,
        })
    }

    fn route_session(&self) -> RouteSession {
        let depth = self.rlm_depth.load(std::sync::atomic::Ordering::Relaxed);
        let core = self.session.blocking_lock().clone();
        let (session_id, name) = core.map_or_else(Default::default, |core| {
            self.runtime.block_on(async {
                (
                    core.session.session_id().await,
                    core.session.session_name().await,
                )
            })
        });
        RouteSession {
            active_id: self
                .config
                .supervisor_link
                .as_ref()
                .map_or_default(|link| link.active_session_id.clone()),
            session_id,
            cwd: self.cwd().display().to_string(),
            name,
            depth,
            is_subagent: depth > 0,
        }
    }

    /// The tokens the session context holds before the dispatched prompt.
    fn context_tokens(&self) -> u64 {
        let Some(core) = self.session.blocking_lock().clone() else {
            return 0;
        };
        let entries = self.runtime.block_on(core.session.entries());
        let window = self.resolve_model().ok().map(|model| model.context_window);
        bh_core::session_engine::turn_boundary::context_usage(&entries, window)
            .and_then(|usage| usage.tokens)
            .unwrap_or(0)
    }
}

#[cfg(test)]
mod tests {
    use crate::agent_engine::{AgentEngineConfig, AgentSessionEngine};
    use crate::engine::SessionEngine as _;
    use crate::engine::{EngineEvent, EngineModelSelection, PromptRequest};

    fn plugin_engine(
        dir: &std::path::Path,
        api: &str,
        plugin_source: &str,
    ) -> std::sync::Arc<AgentSessionEngine> {
        let runtime_sources = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../beehive-runtime/src")
            .canonicalize()
            .expect("dev checkout beehive-runtime sources");
        std::env::set_var("PYTHONPATH", runtime_sources);
        std::env::set_var("BEEHIVE_KERNEL_PYTHON", "/usr/bin/python3");
        let agent_dir = dir.join("agent");
        std::fs::create_dir_all(&agent_dir).unwrap();
        std::fs::write(
            agent_dir.join("models.json"),
            serde_json::json!({"providers": {"battery": {
                "api": api, "baseUrl": "http://127.0.0.1:9", "apiKey": "sk-battery",
                "models": [{"id": "mock-1", "name": "Mock 1", "api": api,
                            "contextWindow": 128_000, "maxTokens": 4096}]
            }}})
            .to_string(),
        )
        .unwrap();
        let plugins = dir.join(".beehive").join("plugins");
        std::fs::create_dir_all(&plugins).unwrap();
        std::fs::write(plugins.join("router.py"), plugin_source).unwrap();
        let engine = std::sync::Arc::new(
            AgentSessionEngine::new(AgentEngineConfig {
                cwd: dir.to_path_buf(),
                agent_dir,
                provider: None,
                model: None,
                api_key: None,
                thinking: None,
                session_dir: None,
                session_file: None,
                faux_script: None,
                supervisor_link: None,
                telemetry_disabled: Some(true),
                cron_store: None,
                queued_steering_probe: None,
            })
            .unwrap(),
        );
        engine.register_arc();
        engine.configure_model(EngineModelSelection {
            provider: Some("plugin".to_string()),
            model: Some("big".to_string()),
            api_key: None,
            thinking: None,
        });
        engine
    }

    fn prompt(engine: &AgentSessionEngine) -> Vec<EngineEvent> {
        let mut events = Vec::new();
        engine.run_prompt(
            0,
            PromptRequest {
                batch: Vec::new(),
                images: Vec::new(),
                message: "hello".to_string(),
                source: "user".to_string(),
                agent_message_id: None,
                custom_message: None,
                streaming_behavior: None,
            },
            &|| false,
            &mut |event| {
                events.push(event);
                true
            },
        );
        events
    }

    const ROUTER: &str = "from beehive_plugin import router_model\n@router_model(id='big', context_window=50_000, max_tokens=1000)\ndef route(ctx):\n    return 'battery/mock-1'\n";

    /// A router session model: the plugin's target serves the turn (the assistant row names it),
    /// clamped to the router's declared limits, and idle summarization follows the last target.
    #[test]
    fn router_plugin_target_serves_the_turn_within_the_declared_limits() {
        let registration =
            bh_ai::faux::register_faux_provider(bh_ai::faux::RegisterFauxProviderOptions {
                provider: Some("battery".to_string()),
                models: Some(vec![bh_ai::faux::FauxModelDefinition {
                    id: "mock-1".to_string(),
                    name: Some("Mock 1".to_string()),
                    reasoning: Some(false),
                    input: Some(vec![bh_types::ai::ModelInput::Text]),
                    cost: None,
                    context_window: Some(128_000),
                    max_tokens: Some(4096),
                }]),
                ..Default::default()
            });
        registration.set_responses(vec![bh_ai::faux::FauxResponseStep::Message(
            bh_ai::faux::faux_assistant_text_message(
                "routed reply",
                bh_ai::faux::FauxAssistantMessageOptions::default(),
            ),
        )]);
        let dir = tempfile::TempDir::new().unwrap();
        let engine = plugin_engine(dir.path(), &registration.api, ROUTER);
        let events = prompt(&engine);
        let turn_end = events
            .iter()
            .find_map(|event| match event {
                EngineEvent::TurnEnd { message, .. } => Some(message.clone()),
                _ => None,
            })
            .expect("the routed turn settled");
        assert_eq!(
            (turn_end["provider"].clone(), turn_end["model"].clone()),
            (serde_json::json!("battery"), serde_json::json!("mock-1"))
        );
        let served = engine.session_model().unwrap();
        assert_eq!(
            (
                served.provider.as_str(),
                served.context_window,
                served.max_tokens
            ),
            ("battery", 50_000, 1000)
        );
        registration.unregister();
    }

    /// A raising plugin fails the turn with the plugin's name and error; nothing is served.
    #[test]
    fn router_plugin_error_fails_the_turn_naming_the_plugin() {
        let dir = tempfile::TempDir::new().unwrap();
        let engine = plugin_engine(
            dir.path(),
            "mock-battery",
            &ROUTER.replace("return 'battery/mock-1'", "raise RuntimeError('nope')"),
        );
        let error = prompt(&engine)
            .into_iter()
            .find_map(|event| match event {
                EngineEvent::Done(Err(error)) => Some(error),
                _ => None,
            })
            .expect("the turn fails at dispatch");
        assert_eq!(
            error,
            format!(
                "router plugin {} failed: RuntimeError: nope",
                dir.path().join(".beehive/plugins/router.py").display()
            )
        );
    }
}
