package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type RouteTurnFacts struct {
	Session       RouteSession
	Turn          RouteTurn
	ThinkingLevel types.ModelThinkingLevel
	ServiceTier   *types.ServiceTier
}

func ResolvePluginRoute(ctx context.Context, host *PluginHost, usage *PlanUsageSource, router *types.Model, available []*types.Model, turn RouteTurnFacts) (*ResolvedImageModel, error) {
	names := make([]string, 0, len(available))
	for _, m := range available {
		names = append(names, m.Provider+"/"+m.ID)
	}
	req := RouteRequest{Model: router.ID, Session: turn.Session, Turn: turn.Turn, Available: names}
	chosen, e := host.Route(ctx, req, usage)
	if e != nil {
		return nil, e
	}
	var target *types.Model
	for _, m := range available {
		if m.Provider+"/"+m.ID == chosen {
			target = m
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("router model plugin/%s chose %q, which is not an available model", router.ID, chosen)
	}
	m := *target
	if router.ContextWindow < m.ContextWindow {
		m.ContextWindow = router.ContextWindow
	}
	if router.MaxTokens < m.MaxTokens {
		m.MaxTokens = router.MaxTokens
	}
	level := turn.ThinkingLevel
	if x, ok := m.ThinkingLevelMap[level]; ok && x == nil {
		level = types.ThinkingLevelMedium
	}
	tier := turn.ServiceTier
	if tier != nil && *tier == types.ServiceTierPriority && !types.SupportsFastMode(&m) {
		x := types.ServiceTierDefault
		tier = &x
	}
	return &ResolvedImageModel{Model: m, ThinkingLevel: level, ServiceTier: tier}, nil
}
func sameModelRef(m *types.Model, ref string) bool {
	return strings.EqualFold(m.Provider+"/"+m.ID, ref)
}
