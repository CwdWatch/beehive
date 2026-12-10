package core

import (
	"database/sql"

	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/db"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"unicode"
)

const workflowMaxBytes = 4 * 1024 * 1024

type Workflow struct {
	Version                      uint32                 `json:"version"`
	Description                  *string                `json:"description,omitempty"`
	Model                        string                 `json:"model"`
	Effort                       *string                `json:"effort,omitempty"`
	Subagents                    *WorkflowSubagents     `json:"subagents,omitempty"`
	OverrideSubagentModels       bool                   `json:"overrideSubagentModels,omitempty"`
	Context                      *WorkflowContext       `json:"context,omitempty"`
	HarnessMemory                *WorkflowHarnessMemory `json:"harnessMemory,omitempty"`
	InteractiveApplyContextField *string                `json:"interactiveApplyContextField,omitempty"`
	Prompt                       string                 `json:"prompt"`
	InputFields                  Fields                 `json:"inputFields"`
	OutputFields                 Fields                 `json:"outputFields"`
}
type WorkflowSubagents struct {
	AllowedModels []string `json:"allowedModels,omitzero"`
	Effort        *string  `json:"effort,omitempty"`
}
type WorkflowContext struct {
	IncludeParentSession bool `json:"includeParentSession"`
	MaxCharacters        *int `json:"maxCharacters,omitempty"`
}
type WorkflowHarnessMemory struct {
	ScopeInputField             string `json:"scopeInputField"`
	InteractiveApplyOutputField string `json:"interactiveApplyOutputField"`
}

func (w Workflow) validate() error {
	if w.Version != 1 {
		return fmt.Errorf("unsupported workflow version %d", w.Version)
	}
	if err := validateWorkflowModel(w.Model, "model"); err != nil {
		return err
	}
	if err := validateWorkflowEffort(w.Effort, "effort"); err != nil {
		return err
	}
	if w.Subagents != nil {
		for _, m := range w.Subagents.AllowedModels {
			if err := validateWorkflowModel(m, "subagents.allowedModels"); err != nil {
				return err
			}
		}
		if err := validateWorkflowEffort(w.Subagents.Effort, "subagents.effort"); err != nil {
			return err
		}
	}
	if w.OverrideSubagentModels && (w.Subagents == nil || w.Subagents.AllowedModels == nil) {
		return fmt.Errorf("overrideSubagentModels requires an explicit subagents.allowedModels list (use [] to forbid descendants)")
	}
	if w.Context != nil && w.Context.MaxCharacters != nil && (*w.Context.MaxCharacters < 4096 || *w.Context.MaxCharacters > 1000000) {
		return fmt.Errorf("context.maxCharacters must be between 4096 and 1000000")
	}
	for name, f := range w.InputFields {
		if err := validateWorkflowChoices(name, f); err != nil {
			return err
		}
	}
	for name, f := range w.OutputFields {
		if err := validateWorkflowChoices(name, f); err != nil {
			return err
		}
	}
	if m := w.HarnessMemory; m != nil {
		f, ok := w.InputFields[m.ScopeInputField]
		if !ok {
			return fmt.Errorf("harnessMemory.scopeInputField names unknown input field %q", m.ScopeInputField)
		}
		if !f.Required || f.Kind != FieldString || len(f.Choices) != 2 || f.Choices[0] != "local" || f.Choices[1] != "global" {
			return fmt.Errorf("harnessMemory.scopeInputField must name a required string field with choices [\"local\", \"global\"]")
		}
		o, ok := w.OutputFields[m.InteractiveApplyOutputField]
		if !ok {
			return fmt.Errorf("harnessMemory.interactiveApplyOutputField names unknown output field %q", m.InteractiveApplyOutputField)
		}
		if !o.Required || o.Kind != FieldArray {
			return fmt.Errorf("harnessMemory.interactiveApplyOutputField must name a required array output field")
		}
	}
	if f := w.InteractiveApplyContextField; f != nil {
		o, ok := w.OutputFields[*f]
		if !ok {
			return fmt.Errorf("interactiveApplyContextField names unknown output field %q", *f)
		}
		if !o.Required || o.Kind != FieldString {
			return fmt.Errorf("interactiveApplyContextField must name a required string output field")
		}
	}
	if strings.TrimSpace(w.Prompt) == "" {
		return fmt.Errorf("workflow prompt cannot be blank")
	}
	for k := range w.InputFields {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("workflow field names cannot be blank")
		}
	}
	for k := range w.OutputFields {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("workflow field names cannot be blank")
		}
	}
	return nil
}
func validateWorkflowChoices(name string, f Field) error {
	if f.Choices == nil {
		return nil
	}
	if len(f.Choices) == 0 {
		return fmt.Errorf("workflow field %q choices cannot be empty", name)
	}
	for i, v := range f.Choices {
		if !valueMatchesType(f.Kind, v) {
			return fmt.Errorf("workflow field %q has a choice with the wrong type", name)
		}
		for _, prior := range f.Choices[:i] {
			if reflect.DeepEqual(workflowComparableValue(v), workflowComparableValue(prior)) {
				return fmt.Errorf("workflow field %q choices must be unique", name)
			}
		}
	}
	return nil
}
func validateWorkflowModel(v, field string) error {
	p, suffix, ok := strings.Cut(v, "/")
	if !ok || p == "" || suffix == "" || strings.ContainsAny(v, "*?[]") || strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("%s requires a qualified provider/model selector, got %q", field, v)
	}
	return nil
}
func validateWorkflowEffort(v *string, field string) error {
	if v == nil {
		return nil
	}
	switch *v {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return nil
	}
	return fmt.Errorf("invalid %s: %q", field, *v)
}
func reservedWorkflowName(n string) bool {
	s := strings.ToUpper(strings.TrimRight(strings.SplitN(n, ".", 2)[0], " "))
	switch s {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	for _, p := range []string{"COM", "LPT"} {
		if strings.HasPrefix(s, p) && len(s) == len(p)+1 && s[len(p)] >= '1' && s[len(p)] <= '9' {
			return true
		}
	}
	return false
}
func validWorkflowName(n string) bool {
	if len(n) == 0 || len(n) > 64 || !((n[0] >= 'a' && n[0] <= 'z') || (n[0] >= '0' && n[0] <= '9')) || reservedWorkflowName(n) {
		return false
	}
	for i := range n {
		b := n[i]
		if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-' || b == '_') {
			return false
		}
	}
	return true
}
func workflowFilename(n string) (string, error) {
	if !validWorkflowName(n) {
		return "", fmt.Errorf("invalid workflow name %q: expected 1–64 lowercase ASCII letters, digits, hyphens or underscores, starting with a letter or digit", n)
	}
	return n + ".json", nil
}
func readWorkflowDir(dir, name string) (*Workflow, error) {
	p := filepath.Join(dir, name)
	fi, e := os.Lstat(p)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("workflow entries must be regular files, not links")
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, workflowMaxBytes+1))
	if e != nil {
		return nil, fmt.Errorf("read workflow definition: %w", e)
	}
	return DecodeWorkflow(b)
}

// DecodeWorkflow parses and validates a workflow definition using the registry schema.
func DecodeWorkflow(b []byte) (*Workflow, error) {
	if len(b) > workflowMaxBytes {
		return nil, fmt.Errorf("workflow definition exceeds %d bytes", workflowMaxBytes)
	}
	var w Workflow
	var e error
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if e = d.Decode(&w); e != nil {
		return nil, e
	}
	var extra json.RawMessage
	if e = d.Decode(&extra); e != io.EOF {
		if e == nil {
			return nil, fmt.Errorf("workflow definition contains trailing JSON")
		}
		return nil, e
	}
	var required struct {
		OverrideSubagentModels json.RawMessage  `json:"overrideSubagentModels"`
		InputFields            *json.RawMessage `json:"inputFields"`
		OutputFields           *json.RawMessage `json:"outputFields"`
		Context                *struct {
			IncludeParentSession *bool `json:"includeParentSession"`
		} `json:"context"`
	}
	if e = json.Unmarshal(b, &required); e != nil {
		return nil, e
	}
	if string(required.OverrideSubagentModels) == "null" {
		return nil, fmt.Errorf("overrideSubagentModels must be a boolean")
	}
	if required.InputFields == nil || required.OutputFields == nil {
		return nil, fmt.Errorf("workflow requires inputFields and outputFields")
	}
	if required.Context != nil && required.Context.IncludeParentSession == nil {
		return nil, fmt.Errorf("workflow context requires includeParentSession")
	}
	if e = w.validate(); e != nil {
		return nil, e
	}
	return &w, nil
}
func workflowProjectDir(cwd string, create bool) (string, error) {
	root, e := filepath.Abs(cwd)
	if e != nil {
		return "", e
	}
	p := filepath.Join(root, ".beehive", "workflows")
	if create {
		if e = os.MkdirAll(p, 0755); e != nil {
			return "", e
		}
	}
	fi, e := os.Stat(p)
	if os.IsNotExist(e) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("workflow path is not a directory")
	}
	return p, nil
}
func workflowOperatorDir() (string, error) {
	p := "/etc/beehive/workflows"
	fi, e := os.Stat(p)
	if os.IsNotExist(e) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("operator workflow path is not a directory")
	}
	if fi.Mode().Perm()&0022 != 0 {
		return "", fmt.Errorf("operator workflow paths must be root-owned and not group/world-writable")
	}
	return p, nil
}
func LoadWorkflowOverride(name string) (Workflow, error) {
	file, e := workflowFilename(name)
	if e != nil {
		return Workflow{}, e
	}
	dir, e := workflowOperatorDir()
	if e != nil {
		return Workflow{}, e
	}
	if dir == "" {
		return Workflow{}, fmt.Errorf("no protected operator workflow registry")
	}
	w, e := readWorkflowDir(dir, file)
	if e != nil {
		return Workflow{}, e
	}
	if w == nil {
		return Workflow{}, fmt.Errorf("protected workflow %q not found", name)
	}
	if !w.OverrideSubagentModels {
		return Workflow{}, fmt.Errorf("workflow %q no longer grants a model override", name)
	}
	return *w, nil
}
func LoadWorkflow(cwd, agentDir, name string) (Workflow, error) {
	file, e := workflowFilename(name)
	if e != nil {
		return Workflow{}, e
	}
	operator, e := workflowOperatorDir()
	if e != nil {
		return Workflow{}, fmt.Errorf("open operator workflow directory: %w", e)
	}
	if operator != "" {
		w, e := readWorkflowDir(operator, file)
		if e != nil {
			return Workflow{}, fmt.Errorf("load operator workflow %q: %w", name, e)
		}
		if w != nil {
			return *w, nil
		}
	}
	project, e := workflowProjectDir(cwd, false)
	if e != nil {
		return Workflow{}, fmt.Errorf("open project workflow directory: %w", e)
	}
	for _, pair := range []struct{ dir, label string }{{project, "project"}} {
		if pair.dir == "" {
			continue
		}
		w, e := readWorkflowDir(pair.dir, file)
		if e != nil {
			return Workflow{}, fmt.Errorf("load %s workflow %q: %w", pair.label, name, e)
		}
		if w != nil {
			if w.OverrideSubagentModels {
				return Workflow{}, fmt.Errorf("overrideSubagentModels is only allowed in the protected operator workflow registry")
			}
			return *w, nil
		}
	}
	d, e := db.OpenHome(agentDir)
	if e != nil {
		return Workflow{}, e
	}
	var data string
	e = d.QueryRow(`SELECT definition FROM workflows WHERE name = ?`, name).Scan(&data)
	if e == sql.ErrNoRows {
		return Workflow{}, fmt.Errorf("workflow %q not found", name)
	}
	if e != nil {
		return Workflow{}, e
	}
	w, e := DecodeWorkflow([]byte(data))
	if e != nil {
		return Workflow{}, fmt.Errorf("load user workflow %q: %w", name, e)
	}
	if w.OverrideSubagentModels {
		return Workflow{}, fmt.Errorf("overrideSubagentModels is only allowed in the protected operator workflow registry")
	}
	return *w, nil
}
func CreateWorkflow(cwd, name string, w Workflow) error {
	file, e := workflowFilename(name)
	if e != nil {
		return e
	}
	if e = w.validate(); e != nil {
		return e
	}
	if w.OverrideSubagentModels {
		return fmt.Errorf("overrideSubagentModels is only allowed in the protected operator workflow registry")
	}
	op, e := workflowOperatorDir()
	if e != nil {
		return e
	}
	if op != "" {
		if _, e = os.Lstat(filepath.Join(op, file)); e == nil {
			return fmt.Errorf("workflow %q is reserved by the operator", name)
		} else if !os.IsNotExist(e) {
			return e
		}
	}
	b, e := json.MarshalIndent(w, "", "  ")
	if e != nil {
		return e
	}
	b = append(b, '\n')
	if len(b) > workflowMaxBytes {
		return fmt.Errorf("workflow definition exceeds %d bytes", workflowMaxBytes)
	}
	dir, e := workflowProjectDir(cwd, true)
	if e != nil {
		return fmt.Errorf("open project workflow directory: %w", e)
	}
	f, e := os.OpenFile(filepath.Join(dir, file), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if e != nil {
		return fmt.Errorf("create project workflow %q without replacing any existing entry: %w", name, e)
	}
	defer f.Close()
	if _, e = f.Write(b); e != nil {
		return e
	}
	return f.Sync()
}
func ListWorkflows(cwd, agentDir string) ([]string, error) {
	op, e := workflowOperatorDir()
	if e != nil {
		return nil, fmt.Errorf("open operator workflow directory: %w", e)
	}
	project, e := workflowProjectDir(cwd, false)
	if e != nil {
		return nil, fmt.Errorf("open project workflow directory: %w", e)
	}
	set := map[string]bool{}
	for _, dir := range []string{op, project} {
		if dir == "" {
			continue
		}
		entries, e := os.ReadDir(dir)
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			if entry.Type().IsRegular() {
				n := strings.TrimSuffix(entry.Name(), ".json")
				if strings.HasSuffix(entry.Name(), ".json") && validWorkflowName(n) {
					set[n] = true
				}
			}
		}
	}
	d, e := db.OpenHome(agentDir)
	if e != nil {
		return nil, e
	}
	rows, e := d.Query(`SELECT name FROM workflows`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if e = rows.Scan(&name); e != nil {
			return nil, e
		}
		set[name] = true
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}
