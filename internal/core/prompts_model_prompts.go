package core

import (
	"encoding/json"
	"fmt"
	beehive "github.com/csmoke66/beehive"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const ModelPromptErrorCustomType = "model_prompt_error"

type ModelPromptResolution struct {
	Extras *string
	Parts  []ModelPromptPart
	Errors []string
}
type modelRule struct {
	patterns, files      []string
	seenMatch, seenFiles bool
}

func stripTOMLComment(line string) (string, error) {
	var quote rune
	escaped := false
	for i, r := range line {
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && r == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
		} else if r == '#' {
			return line[:i], nil
		}
	}
	if quote != 0 {
		return "", fmt.Errorf("unterminated string")
	}
	return line, nil
}

func tomlArrayBalance(text string) int {
	depth := 0
	var quote rune
	escaped := false
	for _, r := range text {
		if escaped {
			escaped = false
			continue
		}
		if quote == '"' && r == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
		} else if r == '[' {
			depth++
		} else if r == ']' {
			depth--
		}
	}
	return depth
}

func parseTOMLStringArray(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") || tomlArrayBalance(value) != 0 {
		return nil, fmt.Errorf("expected an array of strings")
	}
	value = strings.TrimSpace(value[1 : len(value)-1])
	values := []string{}
	for value != "" {
		value = strings.TrimSpace(value)
		if value == "" {
			break
		}
		quote := value[0]
		if quote != '"' && quote != '\'' {
			return nil, fmt.Errorf("expected a quoted string")
		}
		end, escaped := -1, false
		for i := 1; i < len(value); i++ {
			if escaped {
				escaped = false
				continue
			}
			if quote == '"' && value[i] == '\\' {
				escaped = true
				continue
			}
			if value[i] == quote {
				end = i
				break
			}
		}
		if end < 0 {
			return nil, fmt.Errorf("unterminated string")
		}
		raw := value[:end+1]
		var parsed string
		if quote == '"' {
			var err error
			parsed, err = strconv.Unquote(raw)
			if err != nil {
				return nil, err
			}
		} else {
			parsed = raw[1 : len(raw)-1]
		}
		values = append(values, parsed)
		value = strings.TrimSpace(value[end+1:])
		if value == "" {
			break
		}
		if value[0] != ',' {
			return nil, fmt.Errorf("expected a comma between array items")
		}
		value = strings.TrimSpace(value[1:])
	}
	return values, nil
}

func parseRuleMap(text, source string) ([]modelRule, []string) {
	lines := strings.Split(text, "\n")
	rules := []modelRule{}
	errs := []string{}
	for lineNo := 0; lineNo < len(lines); lineNo++ {
		line, err := stripTOMLComment(strings.TrimSpace(lines[lineNo]))
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: line %d: %v", source, lineNo+1, err))
			continue
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "[[rule]]" {
			rules = append(rules, modelRule{})
			continue
		}
		if len(rules) == 0 {
			errs = append(errs, fmt.Sprintf("%s: line %d: expected [[rule]]", source, lineNo+1))
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || (key != "match" && key != "files") {
			errs = append(errs, fmt.Sprintf("%s: invalid rule line: %s", source, line))
			continue
		}
		for tomlArrayBalance(value) > 0 && lineNo+1 < len(lines) {
			lineNo++
			more, commentErr := stripTOMLComment(strings.TrimSpace(lines[lineNo]))
			if commentErr != nil {
				errs = append(errs, fmt.Sprintf("%s: line %d: %v", source, lineNo+1, commentErr))
				break
			}
			value += "\n" + strings.TrimSpace(more)
		}
		values, err := parseTOMLStringArray(value)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: invalid array for %s: %v", source, key, err))
			continue
		}
		current := &rules[len(rules)-1]
		if key == "match" {
			if current.seenMatch {
				errs = append(errs, fmt.Sprintf("%s: duplicate field %q", source, key))
			}
			current.seenMatch = true
			current.patterns = values
			continue
		}
		if current.seenFiles {
			errs = append(errs, fmt.Sprintf("%s: duplicate field %q", source, key))
		}
		current.seenFiles = true
		for _, name := range values {
			clean, err := normalizePromptFile(name, source)
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			current.files = append(current.files, clean)
		}
	}
	for _, rule := range rules {
		if !rule.seenMatch || !rule.seenFiles {
			errs = append(errs, fmt.Sprintf("%s: rule requires match and files arrays", source))
		}
		for _, pattern := range rule.patterns {
			if _, err := compilePromptPattern(pattern); err != nil {
				errs = append(errs, fmt.Sprintf("%s: pattern %q: %v", source, pattern, err))
			}
		}
	}
	return rules, errs
}

func modelPromptGlobRegexp(pattern string) (string, error) {
	var out strings.Builder
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					out.WriteString("(?:.*/)?")
					i += 2
				} else {
					out.WriteString(".*")
					i++
				}
			} else {
				out.WriteString("[^/]*")
			}
		case '?':
			out.WriteString("[^/]")
		case '[':
			j := i + 1
			if j < len(pattern) && pattern[j] == '!' {
				j++
			}
			if j < len(pattern) && pattern[j] == ']' {
				j++
			}
			for j < len(pattern) && pattern[j] != ']' {
				j++
			}
			if j == len(pattern) {
				return "", fmt.Errorf("unclosed character class")
			}
			class := pattern[i+1 : j]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			out.WriteByte('[')
			out.WriteString(class)
			out.WriteByte(']')
			i = j
		case '{':
			j, depth := i+1, 1
			for ; j < len(pattern) && depth > 0; j++ {
				if pattern[j] == '{' {
					depth++
				}
				if pattern[j] == '}' {
					depth--
				}
			}
			if depth != 0 {
				return "", fmt.Errorf("unclosed alternation")
			}
			inner := pattern[i+1 : j-1]
			alternatives := strings.Split(inner, ",")
			if len(alternatives) < 2 {
				return "", fmt.Errorf("alternation requires multiple alternatives")
			}
			out.WriteString("(?:")
			for n, alternative := range alternatives {
				if n > 0 {
					out.WriteByte('|')
				}
				compiled, err := modelPromptGlobRegexp(alternative)
				if err != nil {
					return "", err
				}
				out.WriteString(compiled)
			}
			out.WriteByte(')')
			i = j - 1
		case '}':
			return "", fmt.Errorf("unmatched closing brace")
		case '\\':
			i++
			if i == len(pattern) {
				return "", fmt.Errorf("trailing escape")
			}
			out.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		default:
			out.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	return out.String(), nil
}

func compilePromptPattern(pattern string) (*regexp.Regexp, error) {
	body, err := modelPromptGlobRegexp(pattern)
	if err != nil {
		return nil, err
	}
	return regexp.Compile("(?i)^" + body + "$")
}

func promptPatternMatch(pattern, selector string) bool {
	matcher, err := compilePromptPattern(pattern)
	return err == nil && matcher.MatchString(selector)
}

func LoadModelPrompts(selector *string, agentDir string) ModelPromptResolution {
	return resolvePromptRules(selector, beehive.ModelPromptsJSON, agentDir)
}

func readRegularPromptFile(path string) ([]byte, error) {
	if _, err := os.Lstat(path); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file")
	}
	return os.ReadFile(path)
}

func normalizePromptFile(name, source string) (string, error) {
	clean := filepath.Clean(name)
	if filepath.IsAbs(name) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s: file %q must be a relative path inside the agent directory", source, name)
	}
	if clean == "." {
		clean = ""
	}
	return filepath.ToSlash(clean), nil
}

func selectorSegments(selector string) []string {
	if i := strings.LastIndex(selector, ":"); i >= 0 {
		switch selector[i+1:] {
		case "low", "medium", "high", "xhigh":
			selector = selector[:i]
		}
	}
	return strings.Split(selector, "/")
}

func resolvePromptRules(selector *string, shippedJSON, agentDir string) ModelPromptResolution {
	const shippedSource = "shipped model_prompts.json"
	errs := []string{}
	var doc struct {
		Rule []struct {
			Match []string `json:"match"`
			Files []string `json:"files"`
		} `json:"rule"`
	}
	if shippedJSON != "" {
		decoder := json.NewDecoder(strings.NewReader(shippedJSON))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&doc); err != nil {
			errs = append(errs, shippedSource+": "+err.Error())
		}
	}
	shipped := []modelRule{}
	for _, rule := range doc.Rule {
		current := modelRule{patterns: rule.Match, seenMatch: rule.Match != nil, seenFiles: rule.Files != nil}
		if !current.seenMatch || !current.seenFiles {
			errs = append(errs, shippedSource+": rule requires match and files arrays")
		}
		for _, pattern := range current.patterns {
			if _, err := compilePromptPattern(pattern); err != nil {
				errs = append(errs, fmt.Sprintf("%s: pattern %q: %v", shippedSource, pattern, err))
			}
		}
		for _, name := range rule.Files {
			clean, err := normalizePromptFile(name, shippedSource)
			if err != nil {
				errs = append(errs, err.Error())
			} else {
				current.files = append(current.files, clean)
			}
		}
		shipped = append(shipped, current)
	}
	userPath := filepath.Join(agentDir, "model-prompts.toml")
	user := []modelRule{}
	data, err := readRegularPromptFile(userPath)
	if err == nil {
		var parseErrors []string
		user, parseErrors = parseRuleMap(string(data), userPath)
		errs = append(errs, parseErrors...)
	} else if !os.IsNotExist(err) {
		errs = append(errs, userPath+": "+err.Error())
	}

	shippedContents := map[string]string{}
	for _, asset := range promptBashOverSubprocess {
		if asset.Name != "" {
			shippedContents["bash-over-subprocess.md"] = asset.Body
			break
		}
	}
	contents := map[string]string{}
	for _, layer := range []struct {
		rules  []modelRule
		source string
	}{{shipped, shippedSource}, {user, userPath}} {
		for _, rule := range layer.rules {
			for _, name := range rule.files {
				if _, exists := contents[name]; exists {
					continue
				}
				path := filepath.Join(agentDir, filepath.FromSlash(name))
				resolved, resolveErr := filepath.EvalSymlinks(path)
				if resolveErr == nil {
					rootPath, rootErr := filepath.EvalSymlinks(agentDir)
					if rootErr != nil {
						errs = append(errs, fmt.Sprintf("%s: %s: %v", layer.source, path, rootErr))
						continue
					}
					if !withinPath(rootPath, resolved) {
						errs = append(errs, path+": file resolves outside the agent directory")
						continue
					}
					file, readErr := readRegularPromptFile(resolved)
					if readErr != nil {
						errs = append(errs, fmt.Sprintf("%s: %s: %v", layer.source, path, readErr))
						continue
					}
					contents[name] = string(file)
					continue
				}
				if !os.IsNotExist(resolveErr) {
					errs = append(errs, fmt.Sprintf("%s: %s: %v", layer.source, path, resolveErr))
					continue
				}
				if body, ok := shippedContents[name]; ok {
					contents[name] = body
				} else {
					errs = append(errs, fmt.Sprintf("%s: missing file %q", layer.source, name))
				}
			}
		}
	}
	if len(errs) > 0 {
		return ModelPromptResolution{Errors: errs}
	}
	var segments []string
	if selector != nil {
		segments = selectorSegments(*selector)
	}
	included := []string{}
	seen := map[string]bool{}
	for _, rule := range append(shipped, user...) {
		matched := false
		for _, pattern := range rule.patterns {
			for i := range segments {
				if promptPatternMatch(pattern, strings.Join(segments[i:], "/")) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if matched {
			for _, name := range rule.files {
				if !seen[name] {
					seen[name] = true
					included = append(included, name)
				}
			}
		}
	}
	parts := []ModelPromptPart{}
	for _, name := range included {
		body := strings.TrimSpace(contents[name])
		if body == "" {
			continue
		}
		partName := "model_prompt:" + name
		if name == "bash-over-subprocess.md" && len(promptBashOverSubprocess) > 0 {
			partName = promptBashOverSubprocess[0].Name
		}
		parts = append(parts, ModelPromptPart{partName, body})
	}
	if len(parts) == 0 {
		return ModelPromptResolution{Parts: parts}
	}
	bodies := make([]string, 0, len(parts))
	for _, part := range parts {
		bodies = append(bodies, part.Body)
	}
	extra := strings.Join(bodies, "\n\n")
	return ModelPromptResolution{&extra, parts, nil}
}

func withinPath(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func ModelPromptErrorMessage(errors []string) string {
	return "[model-prompt-error]\n\nPer-model system prompt additions were not applied:\n- " + strings.Join(errors, "\n- ")
}
