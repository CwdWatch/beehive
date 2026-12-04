package core

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

const SkillProblemsCustomType = "skill_problems"

// SkillProblemsNotice formats the startup warning as a display-only custom session message.
func SkillProblemsNotice(problems []SkillStatus, timestamp uint64) types.CustomMessage {
	lines := []string{"Some skills did not load:"}
	for _, status := range problems {
		lines = append(lines, "- "+status.Name+" ("+status.Path+"): "+status.Describe())
	}
	lines = append(lines, "Run `beehive skills` to list every skill and its state.")
	return types.CustomMessage{CustomType: SkillProblemsCustomType, Content: types.UserContent{Text: strings.Join(lines, "\n")}, Display: true, Timestamp: timestamp, Rest: types.OrderedObject{Keys: []string{}, Values: map[string]json.RawMessage{}}}
}
