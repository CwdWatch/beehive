package core

import "strings"

const maxDiffComponents = 100_000

type diffPart struct {
	value          string
	added, removed bool
}

type diffComponent struct {
	count          int
	added, removed bool
	previous       int
}

type diffPathEntry struct {
	oldPos        int
	lastComponent int
}

type diffEngine struct {
	oldTokens, newTokens []string
	components           []diffComponent
}

func jsdiffLineTokens(value string) []string {
	parts := strings.SplitAfter(value, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	tokens := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			tokens = append(tokens, part)
		}
	}
	return tokens
}

func diffLines(oldText, newText string) []diffPart {
	engine := diffEngine{oldTokens: jsdiffLineTokens(oldText), newTokens: jsdiffLineTokens(newText)}
	return engine.run()
}

func (engine *diffEngine) addToPath(path diffPathEntry, added, removed bool, oldPosIncrement int) diffPathEntry {
	if path.lastComponent >= 0 {
		last := engine.components[path.lastComponent]
		if last.added == added && last.removed == removed {
			index := len(engine.components)
			engine.components = append(engine.components, diffComponent{
				count: last.count + 1, added: added, removed: removed, previous: last.previous,
			})
			return diffPathEntry{oldPos: path.oldPos + oldPosIncrement, lastComponent: index}
		}
	}
	index := len(engine.components)
	engine.components = append(engine.components, diffComponent{
		count: 1, added: added, removed: removed, previous: path.lastComponent,
	})
	return diffPathEntry{oldPos: path.oldPos + oldPosIncrement, lastComponent: index}
}

func (engine *diffEngine) extractCommon(basePath *diffPathEntry, diagonalPath int) int {
	newLen, oldLen := len(engine.newTokens), len(engine.oldTokens)
	oldPos := basePath.oldPos
	newPos := oldPos - diagonalPath
	commonCount := 0
	for newPos+1 < newLen && oldPos+1 < oldLen && engine.oldTokens[oldPos+1] == engine.newTokens[newPos+1] {
		newPos++
		oldPos++
		commonCount++
	}
	if commonCount > 0 {
		index := len(engine.components)
		engine.components = append(engine.components, diffComponent{
			count: commonCount, previous: basePath.lastComponent,
		})
		basePath.lastComponent = index
	}
	basePath.oldPos = oldPos
	return newPos
}

func (engine *diffEngine) buildValues(lastComponent int) []diffPart {
	componentIndices := make([]int, 0)
	for index := lastComponent; index >= 0; index = engine.components[index].previous {
		componentIndices = append(componentIndices, index)
	}
	parts := make([]diffPart, 0, len(componentIndices))
	oldPos, newPos := 0, 0
	for i := len(componentIndices) - 1; i >= 0; i-- {
		component := engine.components[componentIndices[i]]
		if component.removed {
			value := strings.Join(engine.oldTokens[oldPos:oldPos+component.count], "")
			oldPos += component.count
			parts = append(parts, diffPart{value: value, removed: true})
		} else {
			value := strings.Join(engine.newTokens[newPos:newPos+component.count], "")
			newPos += component.count
			if !component.added {
				oldPos += component.count
			}
			parts = append(parts, diffPart{value: value, added: component.added})
		}
	}
	return parts
}

func replaceWholeDiff(oldTokens, newTokens []string) []diffPart {
	oldText, newText := strings.Join(oldTokens, ""), strings.Join(newTokens, "")
	parts := make([]diffPart, 0, 2)
	if oldText != "" {
		parts = append(parts, diffPart{value: oldText, removed: true})
	}
	if newText != "" {
		parts = append(parts, diffPart{value: newText, added: true})
	}
	return parts
}

func (engine *diffEngine) run() []diffPart {
	newLen, oldLen := len(engine.newTokens), len(engine.oldTokens)
	editLength := 1
	maxEditLength := newLen + oldLen
	bestPath := map[int]diffPathEntry{
		0: {oldPos: -1, lastComponent: -1},
	}
	basePath := bestPath[0]
	newPos := engine.extractCommon(&basePath, 0)
	bestPath[0] = basePath
	if basePath.oldPos+1 >= oldLen && newPos+1 >= newLen {
		return engine.buildValues(basePath.lastComponent)
	}

	minDiagonal, maxDiagonal := -maxEditLength-1, maxEditLength+1
	for editLength <= maxEditLength {
		var done []diffPart
		diagonalStart := -editLength
		if diagonalStart < minDiagonal {
			diagonalStart = minDiagonal
		}
		diagonalEnd := editLength
		if diagonalEnd > maxDiagonal {
			diagonalEnd = maxDiagonal
		}
		for diagonal := diagonalStart; diagonal <= diagonalEnd; diagonal += 2 {
			if len(engine.components) >= maxDiffComponents {
				return replaceWholeDiff(engine.oldTokens, engine.newTokens)
			}
			removePath, hasRemovePath := bestPath[diagonal-1]
			addPath, hasAddPath := bestPath[diagonal+1]
			addNewPos := addPath.oldPos - diagonal
			canAdd := hasAddPath && addNewPos >= 0 && addNewPos < newLen
			canRemove := hasRemovePath && removePath.oldPos+1 < oldLen
			if !canAdd && !canRemove {
				delete(bestPath, diagonal)
				continue
			}

			var path diffPathEntry
			if !canRemove || (canAdd && removePath.oldPos < addPath.oldPos) {
				path = engine.addToPath(addPath, true, false, 0)
			} else {
				path = engine.addToPath(removePath, false, true, 1)
			}
			newPos = engine.extractCommon(&path, diagonal)
			if path.oldPos+1 >= oldLen && newPos+1 >= newLen {
				done = engine.buildValues(path.lastComponent)
				break
			}
			bestPath[diagonal] = path
			if path.oldPos+1 >= oldLen && diagonal-1 < maxDiagonal {
				maxDiagonal = diagonal - 1
			}
			if newPos+1 >= newLen && diagonal+1 > minDiagonal {
				minDiagonal = diagonal + 1
			}
		}
		if done != nil {
			return done
		}
		editLength++
	}
	return replaceWholeDiff(engine.oldTokens, engine.newTokens)
}
