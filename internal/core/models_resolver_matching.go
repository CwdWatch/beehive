package core

import (
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

func FindExactModelReferenceMatch(ref string, available []types.Model) *types.Model {
	r := strings.TrimSpace(ref)
	if r == "" {
		return nil
	}
	n := strings.ToLower(r)
	var hits []*types.Model
	for i := range available {
		m := &available[i]
		if strings.ToLower(m.Provider+"/"+m.ID) == n {
			hits = append(hits, m)
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	if len(hits) > 1 {
		return nil
	}
	if i := strings.IndexByte(r, '/'); i >= 0 {
		provider, id := strings.TrimSpace(r[:i]), strings.TrimSpace(r[i+1:])
		if provider != "" && id != "" {
			for i := range available {
				m := &available[i]
				if strings.EqualFold(m.Provider, provider) && strings.EqualFold(m.ID, id) {
					hits = append(hits, m)
				}
			}
			if len(hits) == 1 {
				return hits[0]
			}
			if len(hits) > 1 {
				return nil
			}
		}
	}
	for i := range available {
		if strings.EqualFold(available[i].ID, n) {
			hits = append(hits, &available[i])
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return nil
}
func modelIDIsAlias(id string) bool {
	if strings.HasSuffix(id, "-latest") {
		return true
	}
	if len(id) < 9 || id[len(id)-9] != '-' {
		return true
	}
	for _, c := range id[len(id)-8:] {
		if c < '0' || c > '9' {
			return true
		}
	}
	return false
}
func FuzzyMatchModel(pattern string, available []types.Model) *types.Model {
	n := strings.ToLower(pattern)
	hits := []*types.Model{}
	for i := range available {
		m := &available[i]
		if strings.Contains(strings.ToLower(m.ID), n) || strings.Contains(strings.ToLower(m.Name), n) {
			hits = append(hits, m)
		}
	}
	if len(hits) == 0 {
		return nil
	}
	pool := []*types.Model{}
	for _, m := range hits {
		if modelIDIsAlias(m.ID) {
			pool = append(pool, m)
		}
	}
	if len(pool) == 0 {
		pool = hits
	}
	best := pool[0]
	for _, m := range pool[1:] {
		if m.ID > best.ID {
			best = m
		}
	}
	return best
}
func BuildFallbackModel(provider, id string, available []types.Model) *types.Model {
	defaultID := DefaultModelPerProvider(provider)
	if defaultID == nil {
		return nil
	}
	var first, preferred *types.Model
	for i := range available {
		m := &available[i]
		if m.Provider == provider {
			if first == nil {
				first = m
			}
			if m.ID == *defaultID {
				preferred = m
			}
		}
	}
	if first == nil {
		return nil
	}
	src := preferred
	if src == nil {
		src = first
	}
	m := cloneModel(*src)
	m.ID = id
	m.Name = id
	return &m
}
func FindPreferredDefaultModel(available []types.Model) *types.Model {
	for i := range available {
		if d := DefaultModelPerProvider(available[i].Provider); d != nil && available[i].ID == *d {
			return &available[i]
		}
	}
	return nil
}
