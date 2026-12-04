package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const ModelPromptErrorCustomType = "model_prompt_error"

type ModelPromptResolution struct {
	Extras *string
	Parts  []ModelPromptPart
	Errors []string
}
type modelRule struct{ patterns, files []string }

func parseRuleMap(text, source string) ([]modelRule, []string) {
	lines := strings.Split(text, "\n")
	rules := []modelRule{}
	errs := []string{}
	var cur *modelRule
	key := regexp.MustCompile(`^(match|files)\s*=\s*\[(.*)\]`)
	quoted := regexp.MustCompile(`"([^"]*)"`)
	for _, line := range lines {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		if line == "[[rule]]" {
			rules = append(rules, modelRule{})
			cur = &rules[len(rules)-1]
			continue
		}
		if cur == nil || line == "" {
			continue
		}
		m := key.FindStringSubmatch(line)
		if m == nil {
			errs = append(errs, source+": invalid rule line: "+line)
			continue
		}
		vals := []string{}
		for _, v := range quoted.FindAllStringSubmatch(m[2], -1) {
			vals = append(vals, v[1])
		}
		if strings.TrimSpace(strings.ReplaceAll(quoted.ReplaceAllString(m[2], ""), ",", "")) != "" {
			errs = append(errs, source+": invalid array: "+line)
		}
		if m[1] == "match" {
			cur.patterns = vals
		} else {
			for _, f := range vals {
				clean := filepath.Clean(f)
				if filepath.IsAbs(f) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
					errs = append(errs, fmt.Sprintf("%s: file %q must be a relative path inside the agent directory", source, f))
				} else {
					cur.files = append(cur.files, filepath.ToSlash(clean))
				}
			}
		}
	}
	return rules, errs
}
func promptPatternMatch(p, s string) bool {
	p = strings.ToLower(p)
	s = strings.ToLower(s)
	if strings.HasPrefix(p, "*") && strings.HasSuffix(p, "*") {
		return strings.Contains(s, strings.Trim(p, "*"))
	}
	if strings.HasPrefix(p, "*") {
		return strings.HasSuffix(s, p[1:])
	}
	if strings.HasSuffix(p, "*") {
		return strings.HasPrefix(s, p[:len(p)-1])
	}
	return p == s
}
func LoadModelPrompts(selector *string, agentDir string) ModelPromptResolution {
	return resolvePromptRules(selector, promptAssetModelPrompts, agentDir)
}
func resolvePromptRules(selector *string, shippedJSON, agentDir string) ModelPromptResolution {
	errs := []string{}
	var doc struct {
		Rule []struct {
			Match []string `json:"match"`
			Files []string `json:"files"`
		} `json:"rule"`
	}
	if shippedJSON != "" {
		if e := json.Unmarshal([]byte(shippedJSON), &doc); e != nil {
			errs = append(errs, "shipped model_prompts.json: "+e.Error())
		}
	}
	shipped := []modelRule{}
	for _, r := range doc.Rule {
		shipped = append(shipped, modelRule{r.Match, r.Files})
	}
	userpath := filepath.Join(agentDir, "model-prompts.toml")
	user := []modelRule{}
	b, e := os.ReadFile(userpath)
	if e == nil {
		var es []string
		user, es = parseRuleMap(string(b), userpath)
		errs = append(errs, es...)
	} else if !os.IsNotExist(e) {
		errs = append(errs, userpath+": "+e.Error())
	}
	contents := map[string]string{}
	for _, rules := range [][]modelRule{shipped, user} {
		for _, r := range rules {
			for _, f := range r.files {
				if _, ok := contents[f]; ok {
					continue
				}
				path := filepath.Join(agentDir, f)
				b, e := os.ReadFile(path)
				if e != nil {
					if os.IsNotExist(e) {
						errs = append(errs, fmt.Sprintf("%s: missing file %q", userpath, f))
					} else {
						errs = append(errs, fmt.Sprintf("%s: %v", path, e))
					}
					continue
				}
				resolved, _ := filepath.EvalSymlinks(path)
				root, _ := filepath.EvalSymlinks(agentDir)
				if resolved != "" && !withinPath(root, resolved) {
					errs = append(errs, path+": file resolves outside the agent directory")
					continue
				}
				contents[f] = string(b)
			}
		}
	}
	if len(errs) > 0 {
		return ModelPromptResolution{Errors: errs}
	}
	included := []string{}
	if selector != nil {
		s := *selector
		if i := strings.LastIndex(s, ":"); i >= 0 && strings.Contains("low medium high xhigh", s[i+1:]) {
			s = s[:i]
		}
		for _, r := range append(shipped, user...) {
			ok := false
			for _, p := range r.patterns {
				for i := 0; i < len(strings.Split(s, "/")); i++ {
					parts := strings.Split(s, "/")
					if promptPatternMatch(p, strings.Join(parts[i:], "/")) {
						ok = true
					}
				}
			}
			if ok {
				for _, f := range r.files {
					found := false
					for _, v := range included {
						if v == f {
							found = true
						}
					}
					if !found {
						included = append(included, f)
					}
				}
			}
		}
	}
	parts := []ModelPromptPart{}
	for _, f := range included {
		body := strings.TrimSpace(contents[f])
		if body != "" {
			n := "model_prompt:" + f
			if f == "bash-over-subprocess.md" && len(promptBashOverSubprocess) > 0 {
				n = promptBashOverSubprocess[0].Name
			}
			parts = append(parts, ModelPromptPart{n, body})
		}
	}
	if len(parts) == 0 {
		return ModelPromptResolution{Parts: parts}
	}
	x := []string{}
	for _, p := range parts {
		x = append(x, p.Body)
	}
	extra := strings.Join(x, "\n\n")
	return ModelPromptResolution{&extra, parts, nil}
}
func withinPath(root, p string) bool {
	r, e := filepath.Rel(root, p)
	return e == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}
func ModelPromptErrorMessage(errors []string) string {
	sort.Strings([]string{})
	return "[model-prompt-error]\n\nPer-model system prompt additions were not applied:\n- " + strings.Join(errors, "\n- ")
}
