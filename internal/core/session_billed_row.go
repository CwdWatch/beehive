package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type ScanUsage struct {
	Input       uint64          `json:"input"`
	Output      uint64          `json:"output"`
	CacheRead   uint64          `json:"cacheRead"`
	CacheWrite  uint64          `json:"cacheWrite"`
	TotalTokens uint64          `json:"totalTokens"`
	Cost        types.UsageCost `json:"cost"`
}

func (u *ScanUsage) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var value ScanUsage
	for key, dst := range map[string]*uint64{
		"input": &value.Input, "output": &value.Output, "cacheRead": &value.CacheRead,
		"cacheWrite": &value.CacheWrite, "totalTokens": &value.TotalTokens,
	} {
		if raw, ok := fields[key]; ok {
			if string(raw) == "null" || json.Unmarshal(raw, dst) != nil {
				return fmt.Errorf("invalid billed token count %s", key)
			}
		}
	}
	if raw, ok := fields["cost"]; ok {
		var cost map[string]json.RawMessage
		if err := json.Unmarshal(raw, &cost); err != nil || cost == nil {
			return fmt.Errorf("invalid billed usage cost")
		}
		for key, dst := range map[string]*types.JsNumber{
			"input": &value.Cost.Input, "output": &value.Cost.Output, "cacheRead": &value.Cost.CacheRead,
			"cacheWrite": &value.Cost.CacheWrite, "total": &value.Cost.Total,
		} {
			if raw, ok := cost[key]; ok {
				if string(raw) == "null" || json.Unmarshal(raw, dst) != nil {
					return fmt.Errorf("invalid billed cost %s", key)
				}
			}
		}
	}
	*u = value
	return nil
}

type BilledRow struct {
	Usage types.Usage
	Model *[2]string
}
type billedFields struct {
	CustomType string     `json:"customType"`
	Usage      *ScanUsage `json:"usage"`
	Provider   string     `json:"provider"`
	ModelID    string     `json:"modelId"`
	Data       *struct {
		Usage    *ScanUsage `json:"usage"`
		Provider *string    `json:"provider"`
		ModelID  *string    `json:"modelId"`
	} `json:"data"`
}

// UnmarshalJSON matches serde's case-sensitive field names, including in data.
func (f *billedFields) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var value billedFields
	for key, dst := range map[string]any{
		"customType": &value.CustomType, "usage": &value.Usage,
		"provider": &value.Provider, "modelId": &value.ModelID,
	} {
		if raw, ok := fields[key]; ok {
			if err := json.Unmarshal(raw, dst); err != nil {
				return err
			}
		}
	}
	if raw, ok := fields["data"]; ok && string(raw) != "null" {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(raw, &nested); err != nil {
			return err
		}
		value.Data = &struct {
			Usage    *ScanUsage `json:"usage"`
			Provider *string    `json:"provider"`
			ModelID  *string    `json:"modelId"`
		}{}
		for key, dst := range map[string]any{
			"usage": &value.Data.Usage, "provider": &value.Data.Provider, "modelId": &value.Data.ModelID,
		} {
			if field, ok := nested[key]; ok {
				if err := json.Unmarshal(field, dst); err != nil {
					return err
				}
			}
		}
	}
	*f = value
	return nil
}

func makeBilledRow(u ScanUsage, provider, model string) *BilledRow {
	row := &BilledRow{Usage: types.Usage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, TotalTokens: u.TotalTokens, Cost: u.Cost}}
	if provider != "" && model != "" {
		row.Model = &[2]string{provider, model}
	}
	return row
}

// BilledLine identifies and reads usage from supported session JSONL rows.
func BilledLine(kind, line string) *BilledRow {
	if kind != "compaction" && kind != "branch_summary" && kind != "custom" {
		return nil
	}
	var f billedFields
	if json.Unmarshal([]byte(line), &f) != nil {
		return nil
	}
	return billedFromFields(kind, f)
}

// BilledFields extracts billing data from a decoded session row.
func BilledFields(kind string, fields map[string]any) *BilledRow {
	if kind != "compaction" && kind != "branch_summary" && kind != "custom" {
		return nil
	}
	b, _ := json.Marshal(fields)
	var f billedFields
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	return billedFromFields(kind, f)
}
func billedFromFields(kind string, f billedFields) *BilledRow {
	if f.Data != nil && (f.Data.Usage == nil || f.Data.Provider == nil || f.Data.ModelID == nil) {
		return nil
	}
	if kind == "custom" {
		if f.CustomType != ModelUsageCustomType || f.Data == nil {
			return nil
		}
		return makeBilledRow(*f.Data.Usage, *f.Data.Provider, *f.Data.ModelID)
	}
	if f.Usage == nil {
		return nil
	}
	return makeBilledRow(*f.Usage, f.Provider, f.ModelID)
}

// IsModelUsageRow reports the special usage custom row type.
func IsModelUsageRow(customType string) bool {
	return strings.EqualFold(customType, ModelUsageCustomType)
}

// BilledFileEntry classifies a serialized session entry and reads its billing fields.
func BilledFileEntry(entry json.RawMessage) *BilledRow {
	var wrapper map[string]json.RawMessage
	if json.Unmarshal(entry, &wrapper) != nil {
		return nil
	}
	var kind string
	if json.Unmarshal(wrapper["type"], &kind) != nil {
		return nil
	}
	return BilledLine(kind, string(entry))
}
