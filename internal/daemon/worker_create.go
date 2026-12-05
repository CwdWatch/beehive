package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// activeSessionIDOf reads the active session identifier from a create payload.
func activeSessionIDOf(payload []byte) string {
	var value struct {
		ActiveSessionID string `json:"activeSessionId"`
	}
	if json.Unmarshal(payload, &value) != nil {
		return ""
	}
	return value.ActiveSessionID
}

// workerServerCapabilities advertises the factory lane only when the settings opt-in is enabled.
func workerServerCapabilities(agentDir string) []types.DaemonServerCapability {
	return AdvertisedFactoryCapabilities(DefaultServerCapabilities(), core.FactoryEnabled(agentDir))
}

// CreatePayloadRLMDepth parses the optional RLM depth limits without truncation.
func CreatePayloadRLMDepth(payload json.RawMessage) (*uint32, *uint32, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(payload, &values); err != nil {
		return nil, nil, err
	}
	parse := func(key string) (*uint32, error) {
		raw, ok := values[key]
		if !ok || string(raw) == "null" {
			return nil, nil
		}
		var number json.Number
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var decoded any
		if err := decoder.Decode(&decoded); err != nil {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		number, ok = decoded.(json.Number)
		if !ok {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		integer, err := number.Int64()
		if err != nil || integer < 0 || integer > math.MaxUint32 {
			return nil, fmt.Errorf("create %s must be a non-negative integer", key)
		}
		value := uint32(integer)
		return &value, nil
	}
	depth, err := parse("rlmDepth")
	if err != nil {
		return nil, nil, err
	}
	maxDepth, err := parse("rlmMaxDepth")
	return depth, maxDepth, err
}

// CreateRequest contains the validated, worker-local portion of a create command.
// Engine-specific resource decoding is deliberately applied by the create handler.
type CreateRequest struct {
	SessionPath           *string
	NoSession             bool
	Name                  *string
	FlaggedModel          bool
	RequestedThinking     *string
	CWD                   string
	SessionDir            string
	RLMDepth              *uint32
	RLMMaxDepth           *uint32
	ParentSessionPath     *string
	RLMChildID            *string
	ParentActiveSessionID *string
	ParentSessionID       *string
	FactoryChild          bool
	Thinking              *string
	ChildScript           *string
	SpawnedByRequestID    *string
}

// PrepareCreateRequest validates the payload's paths, thinking level, recursion
// limits and runtime identity before any session file is opened.
func PrepareCreateRequest(payload json.RawMessage, agentDir string) (CreateRequest, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return CreateRequest{}, err
	}
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	stringField := func(key string) *string {
		raw, ok := fields[key]
		if !ok {
			return nil
		}
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return nil
		}
		return &value
	}
	boolField := func(key string) bool { var v bool; _ = json.Unmarshal(fields[key], &v); return v }
	expand := func(key string) (*string, error) {
		value := stringField(key)
		if value == nil {
			return nil, nil
		}
		path, err := ExpandTilde(*value)
		if err != nil {
			return nil, err
		}
		return &path, nil
	}
	sessionPath, err := expand("sessionPath")
	if err != nil {
		return CreateRequest{}, err
	}
	cwd := "/"
	if value := stringField("cwd"); value != nil {
		cwd = *value
	}
	sessionDir, err := expand("sessionDir")
	if err != nil {
		return CreateRequest{}, err
	}
	if sessionDir == nil {
		value, e := SessionsDir(agentDir)
		if e != nil {
			return CreateRequest{}, e
		}
		sessionDir = &value
	}
	var thinking *string
	if raw, ok := fields["thinking"]; ok {
		if len(raw) == 0 || raw[0] != '"' {
			return CreateRequest{}, fmt.Errorf("Invalid thinking level: expected a string")
		}
		thinking = stringField("thinking")
		valid := map[string]bool{"off": true, "minimal": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}
		if thinking == nil || !valid[*thinking] {
			value := ""
			if thinking != nil {
				value = *thinking
			}
			return CreateRequest{}, fmt.Errorf("Invalid thinking level %q. Valid values: off, minimal, low, medium, high, xhigh, max", value)
		}
	}
	depth, maxDepth, err := CreatePayloadRLMDepth(payload)
	if err != nil {
		return CreateRequest{}, err
	}
	req := CreateRequest{SessionPath: sessionPath, NoSession: boolField("noSession"), Name: stringField("name"), FlaggedModel: stringField("model") != nil, RequestedThinking: thinking, CWD: cwd, SessionDir: *sessionDir, RLMDepth: depth, RLMMaxDepth: maxDepth, ParentSessionPath: stringField("parentSessionPath"), Thinking: thinking, ChildScript: stringField("childScript"), SpawnedByRequestID: stringField("spawnedByRequestId")}
	if req.NoSession && req.SessionPath != nil {
		return CreateRequest{}, fmt.Errorf("Session cannot be both no-session and session-pathed")
	}
	var metadata map[string]json.RawMessage
	if raw := fields["runtimeMetadata"]; len(raw) != 0 {
		_ = json.Unmarshal(raw, &metadata)
	}
	if raw, ok := metadata["factory"]; ok && string(raw) != "null" {
		req.FactoryChild = true
	}
	var kind string
	_ = json.Unmarshal(metadata["kind"], &kind)
	if kind == "subagent" {
		req.RLMChildID = rawString(metadata["rlmChildId"])
		req.ParentActiveSessionID = rawString(metadata["parentActiveSessionId"])
		req.ParentSessionID = rawString(metadata["parentSessionId"])
	}
	return req, nil
}

func rawString(raw json.RawMessage) *string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}
