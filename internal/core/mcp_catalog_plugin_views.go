package core

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const PinnedFromRecordHint = "This service's catalog source is unavailable; its connection keeps the pinned definition."

type McpPluginView struct {
	ServiceID         string                  `json:"serviceId"`
	Label             string                  `json:"label"`
	ConnectionStatus  McpConnectionViewStatus `json:"connectionStatus"`
	Connectable       bool                    `json:"connectable"`
	AddAccountAllowed *bool                   `json:"addAccountAllowed,omitempty"`
	LoginPending      *bool                   `json:"loginPending,omitempty"`
	UsesOAuth         bool                    `json:"usesOauth"`
	Source            string                  `json:"source"`
	ConnectionIDs     []string                `json:"connectionIds"`
	PasteToken        *bool                   `json:"pasteToken,omitempty"`
	Aliases           []string                `json:"aliases,omitempty"`
	Description       *string                 `json:"description,omitempty"`
	Category          *string                 `json:"category,omitempty"`
	Publisher         *string                 `json:"publisher,omitempty"`
	DocsURL           *string                 `json:"docsUrl,omitempty"`
	SetupHint         *string                 `json:"setupHint,omitempty"`
	Unverified        *bool                   `json:"unverified,omitempty"`
	VerifiedAt        *uint64                 `json:"verifiedAt,omitempty"`
	ToolCount         *int                    `json:"toolCount,omitempty"`
}
type McpBuildViewsInputs struct {
	Services         []McpServiceDescriptor
	UserServers      map[string]McpServerConfig
	Credentials      SnapshotCredentials
	Records          map[string]McpConnectionRecord
	CatalogAvailable bool
}
type McpConnectionView struct {
	ConnectionID string                  `json:"connectionId"`
	ServiceID    *string                 `json:"serviceId,omitempty"`
	Label        string                  `json:"label"`
	Status       McpConnectionViewStatus `json:"status"`
	UsesOAuth    bool                    `json:"usesOauth"`
	Transport    string                  `json:"transport"`
	LoginPending *bool                   `json:"loginPending,omitempty"`
	Source       string                  `json:"source"`
	SetupHint    *string                 `json:"setupHint,omitempty"`
}
type McpCredentialView struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Configured bool   `json:"configured"`
}
type McpAcpServerRow struct {
	Name      string
	Transport string
}

func BuildPluginViews(in McpBuildViewsInputs) []McpPluginView {
	views := make([]McpPluginView, 0, len(in.Services)+len(in.UserServers))
	for _, s := range in.Services {
		status := McpStatusNotConnected
		ids := []string{}
		var hint *string
		connect := freshMcpLoginAllowed(s)
		if s.Setup.Status == SetupStatus("requires-setup") {
			status = McpStatusSetupRequired
			hint = s.Setup.Reason
		}
		if s.Transport.Endpoint() == nil && s.AuthStrategy != AuthStrategy("none") {
			status = McpStatusSetupRequired
		}
		if s.AuthStrategy == AuthStrategy("api_key") {
			status = McpStatusSetupRequired
		}
		if s.AuthStrategy == AuthStrategy("none") {
			connect = false
		}
		if !s.MetadataReviewed {
			hint = strptr("OAuth support has not been verified. Connect checks capabilities and asks for approval before login.")
		}
		state := McpPluginView{ServiceID: s.ServiceID, Label: s.Label, ConnectionStatus: status, Connectable: connect, UsesOAuth: s.AuthStrategy == AuthStrategy("oauth") || s.AuthStrategy == AuthStrategy("unknown"), Source: "catalog", ConnectionIDs: ids, Description: s.Description, Category: s.Category, Publisher: s.Publisher, DocsURL: s.DocsURL, SetupHint: hint}
		if !s.MetadataReviewed {
			x := true
			state.Unverified = &x
		}
		if isPasteableTokenService(s) {
			x := true
			state.PasteToken = &x
		}
		views = append(views, state)
	}
	sort.SliceStable(views, func(i, j int) bool {
		a, b := views[i], views[j]
		return strings.ToLower(a.Label) < strings.ToLower(b.Label)
	})
	return views
}
func FilterPluginViewsByStatus(v []McpPluginView, status string) []McpPluginView {
	out := []McpPluginView{}
	for _, x := range v {
		if status == "all" || x.ConnectionStatus.AsString() == status {
			out = append(out, x)
		}
	}
	return out
}
func SearchPluginViews(v []McpPluginView, q string) []McpPluginView {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return v
	}
	out := []McpPluginView{}
	for _, x := range v {
		fields := []string{x.ServiceID, x.Label, strings.Join(x.Aliases, " ")}
		for _, f := range []*string{x.Description, x.Category, x.Publisher, x.DocsURL} {
			if f != nil {
				fields = append(fields, *f)
			}
		}
		fields = append(fields, x.ConnectionIDs...)
		for _, f := range fields {
			if strings.Contains(strings.ToLower(f), q) {
				out = append(out, x)
				break
			}
		}
	}
	return out
}
func DecodePluginCursor(c *string) (int, error) {
	if c == nil || *c == "" {
		return 0, nil
	}
	for _, r := range *c {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("mcp.list_plugins received an invalid cursor")
		}
	}
	i, err := strconv.Atoi(*c)
	if err != nil {
		return 0, fmt.Errorf("mcp.list_plugins received an invalid cursor")
	}
	return i, nil
}
func PagePluginViews(v []McpPluginView, cursor int, limit int) []McpPluginView {
	if cursor < 0 {
		cursor = 0
	}
	if limit <= 0 {
		return []McpPluginView{}
	}
	if cursor >= len(v) {
		return []McpPluginView{}
	}
	end := cursor + limit
	if end > len(v) {
		end = len(v)
	}
	return v[cursor:end]
}
