package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

type workflowRun struct {
	key, name, state string
	output           json.RawMessage
	err              *string
}
type WorkflowRunRegistry struct {
	mu         sync.Mutex
	byKey      map[string]string
	finished   []string
	runs       map[string]*workflowRun
	idSequence uint64
}

func NewWorkflowRunRegistry() *WorkflowRunRegistry {
	return &WorkflowRunRegistry{byKey: map[string]string{}, runs: map[string]*workflowRun{}}
}
func (r *WorkflowRunRegistry) Begin(generation, name string, input json.RawMessage) (string, bool) {
	canonical := strings.TrimSpace(string(input))
	if json.Valid(input) {
		if encoded, err := canonicalWorkflowInput(input); err == nil {
			canonical = string(encoded)
		}
	}
	key := generation + "\x00" + name + "\x00" + canonical
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.byKey[key]; ok {
		return id, true
	}
	raw := make([]byte, 16)
	id := ""
	if _, err := rand.Read(raw); err != nil {
		r.idSequence++
		id = fmt.Sprintf("fallback-%d", r.idSequence)
	} else {
		id = hex.EncodeToString(raw)
	}
	r.byKey[key] = id
	r.runs[id] = &workflowRun{key: key, name: name, state: "queued"}
	return id, false
}

// canonicalWorkflowInput matches the ordered serde_json Value used for admission.
func canonicalWorkflowInput(input json.RawMessage) (json.RawMessage, error) {
	input = json.RawMessage(strings.TrimSpace(string(input)))
	switch input[0] {
	case '{':
		var object types.OrderedObject
		if err := json.Unmarshal(input, &object); err != nil {
			return nil, err
		}
		for _, key := range object.Keys {
			value, err := canonicalWorkflowInput(object.Values[key])
			if err != nil {
				return nil, err
			}
			object.Set(key, value)
		}
		return json.Marshal(object)
	case '[':
		var array []json.RawMessage
		if err := json.Unmarshal(input, &array); err != nil {
			return nil, err
		}
		for i, item := range array {
			value, err := canonicalWorkflowInput(item)
			if err != nil {
				return nil, err
			}
			array[i] = value
		}
		return json.Marshal(array)
	default:
		var value any
		decoder := json.NewDecoder(strings.NewReader(string(input)))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if number, ok := value.(json.Number); ok && strings.ContainsAny(string(number), ".eE") {
			if parsed, err := strconv.ParseFloat(string(number), 64); err == nil {
				text := strconv.FormatFloat(parsed, 'g', -1, 64)
				if !strings.ContainsAny(text, ".eE") {
					text += ".0"
				}
				value = json.Number(text)
			}
		}
		return json.Marshal(value)
	}
}

func (r *WorkflowRunRegistry) MarkRunning(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if run := r.runs[id]; run != nil {
		run.state = "running"
	}
}
func (r *WorkflowRunRegistry) Finish(id string, output json.RawMessage, runErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[id]
	if run == nil {
		return
	}
	if runErr == nil {
		run.state = "completed"
		run.output = append(json.RawMessage(nil), output...)
	} else {
		run.state = "failed"
		text := runErr.Error()
		run.err = &text
	}
	r.finishLocked(id, run)
}
func (r *WorkflowRunRegistry) Fail(id, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[id]
	if run == nil {
		return
	}
	run.state = "failed"
	run.err = &message
	r.finishLocked(id, run)
}
func (r *WorkflowRunRegistry) finishLocked(id string, run *workflowRun) {
	delete(r.byKey, run.key)
	r.finished = append(r.finished, id)
	if len(r.finished) > 128 {
		old := r.finished[0]
		r.finished = r.finished[1:]
		delete(r.runs, old)
	}
}
func (r *WorkflowRunRegistry) Status(id string) (json.RawMessage, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	run := r.runs[id]
	if run == nil {
		return nil, false
	}
	value := struct {
		RunID    string          `json:"runId"`
		Workflow string          `json:"workflow"`
		State    string          `json:"state"`
		Output   json.RawMessage `json:"output,omitempty"`
		Error    *string         `json:"error,omitempty"`
	}{id, run.name, run.state, run.output, run.err}
	raw, err := json.Marshal(value)
	return raw, err == nil
}
