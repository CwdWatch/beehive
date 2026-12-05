package core

import (
	"fmt"
	"strconv"
	"strings"
)

func generateDiffString(oldContent, newContent string, contextLines, startLine int) string {
	parts := diffLines(oldContent, newContent)
	oldLines, newLines := strings.Split(oldContent, "\n"), strings.Split(newContent, "\n")
	baseLine := 0
	if startLine > 1 {
		baseLine = startLine - 1
	}
	maxLines := len(oldLines)
	if len(newLines) > maxLines {
		maxLines = len(newLines)
	}
	width := len(strconv.Itoa(baseLine + maxLines))
	oldNum, newNum := startLine, startLine
	lastChange := false
	var out []string
	for i, p := range parts {
		raw := strings.Split(p.value, "\n")
		if len(raw) > 0 && raw[len(raw)-1] == "" {
			raw = raw[:len(raw)-1]
		}
		if p.added || p.removed {
			for _, line := range raw {
				if p.added {
					out = append(out, fmt.Sprintf("+%*d %s", width, newNum, line))
					newNum++
				} else {
					out = append(out, fmt.Sprintf("-%*d %s", width, oldNum, line))
					oldNum++
				}
			}
			lastChange = true
			continue
		}
		next := i+1 < len(parts) && (parts[i+1].added || parts[i+1].removed)
		show := 0
		skip := 0
		if lastChange && next {
			if len(raw) <= contextLines*2 {
				show = len(raw)
			} else {
				show = contextLines
				skip = len(raw) - 2*contextLines
			}
		} else if lastChange {
			show = contextLines
			if show > len(raw) {
				show = len(raw)
			}
			skip = len(raw) - show
		} else if next {
			skip = len(raw) - contextLines
			if skip < 0 {
				skip = 0
			}
			show = len(raw) - skip
		} else {
			oldNum += len(raw)
			newNum += len(raw)
			lastChange = false
			continue
		}
		if lastChange && next {
			for _, line := range raw[:show] {
				out = append(out, fmt.Sprintf(" %*d %s", width, oldNum, line))
				oldNum++
				newNum++
			}
			if skip > 0 {
				out = append(out, " "+strings.Repeat(" ", width)+" ...")
				oldNum += skip
				newNum += skip
			}
			for _, line := range raw[show+skip:] {
				out = append(out, fmt.Sprintf(" %*d %s", width, oldNum, line))
				oldNum++
				newNum++
			}
		} else {
			if skip > 0 {
				out = append(out, " "+strings.Repeat(" ", width)+" ...")
				oldNum += skip
				newNum += skip
			}
			for _, line := range raw[skip : skip+show] {
				out = append(out, fmt.Sprintf(" %*d %s", width, oldNum, line))
				oldNum++
				newNum++
			}
		}
		lastChange = false
	}
	return strings.Join(out, "\n")
}
