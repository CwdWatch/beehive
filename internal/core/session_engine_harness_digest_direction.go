package core

// recentMessageTextsNewestFirst selects the newest four user/assistant texts,
// in reverse chronological order, for harness-digest relevance ranking.
func recentMessageTextsNewestFirst(texts []string) []string {
	if len(texts) == 0 {
		return nil
	}
	start := len(texts) - 4
	if start < 0 {
		start = 0
	}
	out := make([]string, 0, len(texts)-start)
	for i := len(texts) - 1; i >= start; i-- {
		out = append(out, texts[i])
	}
	return out
}
