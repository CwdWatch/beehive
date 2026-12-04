package types

import "encoding/json"

type OpenRouterRouting struct {
	AllowFallbacks         *bool               `json:"allowFallbacks,omitempty"`
	RequireParameters      *bool               `json:"requireParameters,omitempty"`
	DataCollection         *DataCollection     `json:"dataCollection,omitempty"`
	Zdr                    *bool               `json:"zdr,omitempty"`
	EnforceDistillableText *bool               `json:"enforceDistillableText,omitempty"`
	Order                  []string            `json:"order,omitempty"`
	Only                   []string            `json:"only,omitempty"`
	Ignore                 []string            `json:"ignore,omitempty"`
	Quantizations          []string            `json:"quantizations,omitempty"`
	Sort                   json.RawMessage     `json:"sort,omitempty"`
	MaxPrice               *OpenRouterMaxPrice `json:"maxPrice,omitempty"`
	PreferredMinThroughput json.RawMessage     `json:"preferredMinThroughput,omitempty"`
	PreferredMaxLatency    json.RawMessage     `json:"preferredMaxLatency,omitempty"`
}
type DataCollection string

const (
	DataCollectionDeny  DataCollection = "deny"
	DataCollectionAllow DataCollection = "allow"
)

type OpenRouterSort struct {
	Metric    *string
	By        *string
	Partition *string
}
type OpenRouterMaxPrice struct {
	Prompt     json.RawMessage `json:"prompt,omitempty"`
	Completion json.RawMessage `json:"completion,omitempty"`
	Image      json.RawMessage `json:"image,omitempty"`
	Audio      json.RawMessage `json:"audio,omitempty"`
	Request    json.RawMessage `json:"request,omitempty"`
}
type NumOrString struct {
	Number *JsNumber
	String *string
}
type OpenRouterThreshold struct {
	Scalar *JsNumber
	P50    *JsNumber `json:"p50,omitempty"`
	P75    *JsNumber `json:"p75,omitempty"`
	P90    *JsNumber `json:"p90,omitempty"`
	P99    *JsNumber `json:"p99,omitempty"`
}
type VercelGatewayRouting struct {
	Only  []string `json:"only,omitempty"`
	Order []string `json:"order,omitempty"`
}
