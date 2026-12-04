package daemon

import "fmt"

const PluginProvider = "plugin"

type PluginRouteFacts struct {
	EstimatedInputTokens uint64
	HasImages            bool
	ThinkingLevel        string
	ServiceTier          string
}
type RoutedModel struct {
	Provider string
	ID       string
}
type PluginRouteResolver func(router RoutedModel, available []RoutedModel, facts PluginRouteFacts) (RoutedModel, error)

// ResolvePluginTurnRoute asks the plugin router for one target and never falls back on failure.
func ResolvePluginTurnRoute(router RoutedModel, catalog []RoutedModel, policy DaemonAllowlist, facts PluginRouteFacts, resolve PluginRouteResolver) (RoutedModel, error) {
	if router.Provider != PluginProvider {
		return router, nil
	}
	available := make([]RoutedModel, 0, len(catalog))
	for _, model := range catalog {
		if model.Provider != PluginProvider && policy.AllowsModel(model.Provider, model.ID) {
			available = append(available, model)
		}
	}
	if resolve == nil {
		return RoutedModel{}, fmt.Errorf("plugin route resolver unavailable")
	}
	target, err := resolve(router, available, facts)
	if err != nil {
		return RoutedModel{}, err
	}
	if target.Provider == PluginProvider {
		return RoutedModel{}, fmt.Errorf("plugin router cannot route to another plugin")
	}
	if !policy.AllowsModel(target.Provider, target.ID) {
		return RoutedModel{}, fmt.Errorf("plugin route target %s/%s is disallowed", target.Provider, target.ID)
	}
	return target, nil
}
