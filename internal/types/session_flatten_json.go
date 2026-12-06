package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

func (g *GitContext) UnmarshalJSON(b []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("git context must be an object")
	}
	var result GitContext
	for key, target := range map[string]**string{"repoUrl": &result.RepoURL, "commit": &result.Commit, "branch": &result.Branch} {
		if raw, ok := fields[key]; ok {
			if err := json.Unmarshal(raw, target); err != nil {
				return err
			}
		}
	}
	*g = result
	return nil
}

func (h SessionHeader) MarshalJSON() ([]byte, error) {
	o := NewOrderedObject()
	put := func(k string, v any) {
		b, e := json.Marshal(v)
		if e == nil {
			o.Set(k, b)
		}
	}
	if h.Version != nil {
		put("version", h.Version)
	}
	put("id", h.ID)
	put("timestamp", h.Timestamp)
	put("cwd", h.Cwd)
	if h.ParentSession != nil {
		put("parentSession", h.ParentSession)
	}
	if h.RlmDepth != nil {
		put("rlmDepth", h.RlmDepth)
	}
	if h.Git != nil {
		put("git", h.Git)
	}
	for _, k := range h.Rest.Keys {
		if _, known := o.Values[k]; !known {
			if v, ok := h.Rest.Values[k]; ok {
				o.Set(k, v)
			}
		}
	}
	return json.Marshal(o)
}
func validSessionID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\:")
}

func (h *SessionHeader) UnmarshalJSON(b []byte) error {
	var o OrderedObject
	if e := json.Unmarshal(b, &o); e != nil {
		return e
	}
	if o.Values == nil {
		return fmt.Errorf("session header must be an object")
	}
	*h = SessionHeader{}
	for _, key := range []string{"id", "timestamp", "cwd"} {
		raw, ok := o.Values[key]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("session header missing %s", key)
		}
	}
	decode := func(k string, v any) error {
		if raw := o.Values[k]; len(raw) > 0 {
			return json.Unmarshal(raw, v)
		}
		return nil
	}
	if e := decode("version", &h.Version); e != nil {
		return e
	}
	if e := decode("id", &h.ID); e != nil {
		return e
	}
	if e := decode("timestamp", &h.Timestamp); e != nil {
		return e
	}
	if e := decode("cwd", &h.Cwd); e != nil {
		return e
	}
	if e := decode("parentSession", &h.ParentSession); e != nil {
		return e
	}
	if e := decode("rlmDepth", &h.RlmDepth); e != nil {
		return e
	}
	if e := decode("git", &h.Git); e != nil {
		return e
	}
	if !validSessionID(h.ID) {
		return fmt.Errorf("invalid session id %q", h.ID)
	}
	known := map[string]bool{"version": true, "id": true, "timestamp": true, "cwd": true, "parentSession": true, "rlmDepth": true, "git": true}
	h.Rest = NewOrderedObject()
	for _, k := range o.Keys {
		if !known[k] {
			h.Rest.Set(k, o.Values[k])
		}
	}
	return nil
}
func (e EntryBase) MarshalJSON() ([]byte, error) {
	o := NewOrderedObject()
	put := func(k string, v any) {
		b, err := json.Marshal(v)
		if err == nil {
			o.Set(k, b)
		}
	}
	if e.ID != nil {
		put("id", e.ID)
	} else {
		o.Set("id", json.RawMessage("null"))
	}
	if e.ParentID != nil {
		put("parentId", e.ParentID)
	} else {
		o.Set("parentId", json.RawMessage("null"))
	}
	if e.Timestamp != nil {
		put("timestamp", e.Timestamp)
	} else {
		o.Set("timestamp", json.RawMessage("null"))
	}
	for _, k := range e.Rest.Keys {
		if _, ok := o.Values[k]; !ok {
			o.Set(k, e.Rest.Values[k])
		}
	}
	return json.Marshal(o)
}
func (e *EntryBase) UnmarshalJSON(b []byte) error {
	var o OrderedObject
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	decode := func(k string, v any) error {
		if x := o.Values[k]; len(x) > 0 {
			return json.Unmarshal(x, v)
		}
		return nil
	}
	if err := decode("id", &e.ID); err != nil {
		return err
	}
	if err := decode("parentId", &e.ParentID); err != nil {
		return err
	}
	if err := decode("timestamp", &e.Timestamp); err != nil {
		return err
	}
	known := map[string]bool{"id": true, "parentId": true, "timestamp": true, "type": true}
	e.Rest = NewOrderedObject()
	for _, k := range o.Keys {
		if !known[k] {
			e.Rest.Set(k, o.Values[k])
		}
	}
	return nil
}
func (e CustomEntry) MarshalJSON() ([]byte, error) {
	o := NewOrderedObject()
	b, _ := json.Marshal(e.CustomType)
	o.Set("customType", b)
	if len(e.Data) > 0 {
		o.Set("data", e.Data)
	}
	for _, k := range e.Rest.Keys {
		if _, ok := o.Values[k]; !ok {
			o.Set(k, e.Rest.Values[k])
		}
	}
	return json.Marshal(o)
}
func (e *CustomEntry) UnmarshalJSON(b []byte) error {
	var o OrderedObject
	if err := json.Unmarshal(b, &o); err != nil {
		return err
	}
	if raw := o.Values["customType"]; !jsonStringValue(raw, &e.CustomType) {
		return fmt.Errorf("customType required")
	}
	e.Data = o.Values["data"]
	if string(e.Data) == "null" {
		e.Data = nil
	}
	e.Rest = NewOrderedObject()
	for _, k := range o.Keys {
		if k != "customType" && k != "data" {
			e.Rest.Set(k, o.Values[k])
		}
	}
	return nil
}
