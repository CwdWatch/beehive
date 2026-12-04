package core

import "strings"

type diffPart struct {
	value          string
	added, removed bool
}

func diffLines(oldText, newText string) []diffPart {
	a, b := lineTokens(oldText), lineTokens(newText)
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	var out []diffPart
	add := func(v string, ins, del bool) {
		if v == "" {
			return
		}
		if len(out) > 0 && out[len(out)-1].added == ins && out[len(out)-1].removed == del {
			out[len(out)-1].value += v
		} else {
			out = append(out, diffPart{v, ins, del})
		}
	}
	for i, j := 0, 0; i < n || j < m; {
		if i < n && j < m && a[i] == b[j] {
			add(a[i], false, false)
			i++
			j++
		} else if j < m && (i == n || dp[i][j+1] > dp[i+1][j]) {
			add(b[j], true, false)
			j++
		} else {
			add(a[i], false, true)
			i++
		}
	}
	return out
}
func lineTokens(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r\n")
	}
	return lines
}
