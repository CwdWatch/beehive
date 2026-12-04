package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

type GoalSnapshot struct {
	ID          string  `json:"id,omitempty"`
	Objective   string  `json:"objective"`
	Status      string  `json:"status"`
	TokenBudget *uint32 `json:"tokenBudget,omitempty"`
	TokensUsed  uint64  `json:"tokensUsed,omitempty"`
}

func FormatGoal(g GoalSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s\nStatus: %s", g.Objective, g.Status)
	if g.TokenBudget != nil {
		fmt.Fprintf(&b, "\nToken budget: %d", *g.TokenBudget)
		if g.TokensUsed > 0 {
			fmt.Fprintf(&b, " (%d used)", g.TokensUsed)
		}
	}
	return b.String()
}
func PrintGoalJSON(raw json.RawMessage) {
	var g GoalSnapshot
	if json.Unmarshal(raw, &g) != nil {
		fmt.Println(string(raw))
		return
	}
	fmt.Println(FormatGoal(g))
}
