package types

var ExtendedThinkingLevels = []ModelThinkingLevel{ThinkingLevelOff, ThinkingLevelMinimal, ThinkingLevelLow, ThinkingLevelMedium, ThinkingLevelHigh, ThinkingLevelXhigh, ThinkingLevelMax}
var SupportedThinkingLevels = ExtendedThinkingLevels

func ThinkingLevelIndex(l ModelThinkingLevel) int {
	for i, v := range ExtendedThinkingLevels {
		if v == l {
			return i
		}
	}
	return 0
}
func SupportsThinking(m *Model) bool {
	if m.Reasoning {
		return true
	}
	for _, v := range m.ThinkingLevelMap {
		if v != nil {
			return true
		}
	}
	return false
}
func GetSupportedThinkingLevels(m *Model) []ModelThinkingLevel {
	if !SupportsThinking(m) {
		return []ModelThinkingLevel{ThinkingLevelOff}
	}
	out := []ModelThinkingLevel{}
	for _, l := range ExtendedThinkingLevels {
		v, ok := m.ThinkingLevelMap[l]
		if ok && v == nil {
			continue
		}
		if !ok && (l == ThinkingLevelXhigh || l == ThinkingLevelMax) {
			continue
		}
		out = append(out, l)
	}
	return out
}
func ClampThinkingLevel(m *Model, l ModelThinkingLevel) ModelThinkingLevel {
	a := GetSupportedThinkingLevels(m)
	for _, v := range a {
		if v == l {
			return l
		}
	}
	idx := ThinkingLevelIndex(l)
	for _, v := range ExtendedThinkingLevels[idx:] {
		for _, x := range a {
			if x == v {
				return v
			}
		}
	}
	for i := idx - 1; i >= 0; i-- {
		for _, x := range a {
			if x == ExtendedThinkingLevels[i] {
				return x
			}
		}
	}
	return ThinkingLevelOff
}
func MinimumReasoning(m *Model) *ModelThinkingLevel {
	v := ClampThinkingLevel(m, ThinkingLevelOff)
	if v == ThinkingLevelOff {
		return nil
	}
	return &v
}
func ModelsAreEqual(a, b *Model) bool {
	return a != nil && b != nil && a.ID == b.ID && a.Provider == b.Provider
}
func ThinkingLevelFromStr(s string) *ModelThinkingLevel {
	for _, v := range ExtendedThinkingLevels {
		if v.WireName() == s {
			return &v
		}
	}
	return nil
}
func ThinkingLevelMapFromPairs(pairs []struct {
	Level ModelThinkingLevel
	Value *string
}) map[ModelThinkingLevel]*string {
	m := map[ModelThinkingLevel]*string{}
	for _, p := range pairs {
		m[p.Level] = p.Value
	}
	return m
}
