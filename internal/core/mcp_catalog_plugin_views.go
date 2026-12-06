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

var API_KEY_CREDENTIALS = [][2]string{
	{SERPER_CREDENTIAL_ID, SERPER_CREDENTIAL_NAME},
	{ECO_CREDENTIAL_ID, ECO_CREDENTIAL_NAME},
}

func ApiKeyCredentialViews(credentials SnapshotCredentials) []McpCredentialView {
	views := make([]McpCredentialView, 0, len(API_KEY_CREDENTIALS))
	for _, row := range API_KEY_CREDENTIALS {
		credential := credentials.Get(row[0])
		views = append(views, McpCredentialView{ID: row[0], Label: row[1], Configured: credential != nil && credential.Type == "api_key"})
	}
	return views
}

func AcpServerRowsFromConfigs(configs []AcpMcpServerConfig) []McpAcpServerRow {
	rows := make([]McpAcpServerRow, 0, len(configs))
	for _, config := range configs {
		rows = append(rows, McpAcpServerRow{Name: config.Name, Transport: config.Type})
	}
	return rows
}

func notConnectedCatalogView(s McpServiceDescriptor) McpPluginView {
	http := s.Transport.Endpoint() != nil
	var hint *string
	switch {
	case s.Setup.Status == SetupStatus("requires-setup"):
		if s.Setup.Reason != nil {
			hint = s.Setup.Reason
		} else {
			hint = strptr("This service requires manual setup before it can be connected.")
		}
	case s.Setup.Status == SetupStatus("ready") && !http:
		hint = strptr("This service uses a stdio adapter or a tenant URL template. Add it manually with /mcp add.")
	case s.Setup.Status == SetupStatus("ready") && s.AuthStrategy == AuthStrategy("api_key"):
		hint = strptr("This service requires an API key. Add it manually with /mcp add.")
	case s.Setup.Status == SetupStatus("ready") && s.AuthStrategy == AuthStrategy("none"):
		hint = strptr("No login required. Add it manually with /mcp add to use it.")
	case s.Setup.Status == SetupStatus("ready") && !s.MetadataReviewed:
		hint = strptr("OAuth support has not been verified. Connect checks capabilities and asks for approval before login.")
	}
	status := McpStatusNotConnected
	if (s.Setup.Status == SetupStatus("requires-setup") || !http) && s.AuthStrategy != AuthStrategy("none") || s.AuthStrategy == AuthStrategy("api_key") {
		status = McpStatusSetupRequired
	}
	v := McpPluginView{ServiceID: s.ServiceID, Label: s.Label, ConnectionStatus: status, Connectable: freshMcpLoginAllowed(s), AddAccountAllowed: boolptr(freshMcpLoginAllowed(s)), UsesOAuth: s.AuthStrategy == AuthStrategy("oauth") || s.AuthStrategy == AuthStrategy("unknown"), Source: "catalog", ConnectionIDs: []string{}, Description: s.Description, Category: s.Category, Publisher: s.Publisher, DocsURL: s.DocsURL, SetupHint: hint}
	if len(s.Aliases) > 0 {
		v.Aliases = s.Aliases
	}
	if !s.MetadataReviewed {
		v.Unverified = boolptr(true)
	}
	if isPasteableTokenService(s) {
		v.PasteToken = boolptr(true)
	}
	return v
}

func baseCatalogServiceView(s McpServiceDescriptor, creds SnapshotCredentials, records map[string]McpConnectionRecord, catalogAvailable bool) McpPluginView {
	if s.Transport.Kind != "http" {
		return notConnectedCatalogView(s)
	}
	accounts := accountStatesFor(s, creds, records)
	if len(accounts) == 0 {
		v := notConnectedCatalogView(s)
		if s.PinnedFromRecord && catalogAvailable {
			v.SetupHint = strptr(PinnedFromRecordHint)
		}
		return v
	}
	anyConnected, anyPending, anyError := false, false, false
	for _, a := range accounts {
		anyConnected = anyConnected || a.Status == McpStatusConnected
		anyPending = anyPending || a.Status == McpStatusPending
		anyError = anyError || a.Status == McpStatusError
	}
	status := McpStatusNotConnected
	if anyConnected {
		status = McpStatusConnected
	} else if anyPending {
		status = McpStatusPending
	} else if anyError {
		status = McpStatusError
	}
	var newest *McpAccountState
	for i := range accounts {
		a := &accounts[i]
		if a.Status == McpStatusConnected && (newest == nil || derefUint(a.VerifiedAt) > derefUint(newest.VerifiedAt)) {
			newest = a
		}
	}
	var hint *string
	for _, wanted := range []McpConnectionViewStatus{McpStatusPending, McpStatusError, McpStatusNotConnected} {
		for _, a := range accounts {
			if (wanted == McpStatusPending && a.LoginPending || wanted != McpStatusPending && a.Status == wanted) && a.SetupHint != nil {
				hint = a.SetupHint
				break
			}
		}
		if hint != nil {
			break
		}
	}
	if s.PinnedFromRecord && catalogAvailable {
		hint = strptr(PinnedFromRecordHint)
	}
	key := mcpCredentialKey(s.ServiceID)
	pending := false
	ids := make([]string, 0, len(accounts))
	for _, a := range accounts {
		pending = pending || a.LoginPending
		ids = append(ids, a.ConnectionID)
	}
	connectable := !pending && (status == McpStatusError || status == McpStatusNotConnected) && mcpLoginEligibility(s.ServiceID, &s, nil, nil, recordPtr(records, s.ServiceID), creds.Get(key), false, false).Allowed
	v := McpPluginView{ServiceID: s.ServiceID, Label: s.Label, ConnectionStatus: status, Connectable: connectable, AddAccountAllowed: boolptr(freshMcpLoginAllowed(s) && !pending), LoginPending: truthy(pending), UsesOAuth: s.AuthStrategy == AuthStrategy("oauth") || s.AuthStrategy == AuthStrategy("unknown"), Source: "catalog", ConnectionIDs: ids, Description: s.Description, Category: s.Category, Publisher: s.Publisher, DocsURL: s.DocsURL, SetupHint: hint}
	if len(s.Aliases) > 0 {
		v.Aliases = s.Aliases
	}
	if isPasteableTokenService(s) {
		v.PasteToken = boolptr(true)
	}
	if !s.MetadataReviewed {
		v.Unverified = boolptr(true)
	}
	if newest != nil {
		v.VerifiedAt = newest.VerifiedAt
		v.ToolCount = newest.ToolCount
	}
	return v
}

func catalogServiceView(s McpServiceDescriptor, creds SnapshotCredentials, records map[string]McpConnectionRecord, reservedConfig *McpServerConfig, available bool) McpPluginView {
	v := baseCatalogServiceView(s, creds, records, available)
	ownership := reservedMcpOwnership(&s, reservedConfig)
	switch ownership.Kind {
	case "disabled":
		v.ConnectionStatus = McpStatusDisabled
		v.Connectable = false
		v.AddAccountAllowed = boolptr(false)
		v.SetupHint = strptr("Disabled in settings.")
	case "conflict":
		v.ConnectionStatus = McpStatusError
		v.Connectable = false
		v.AddAccountAllowed = boolptr(false)
		v.SetupHint = strptr(ownership.Hint)
	}
	return v
}

func userServerView(name string, config McpServerConfig, creds SnapshotCredentials, records map[string]McpConnectionRecord) McpPluginView {
	disabled := config.Enabled != nil && !*config.Enabled
	if config.Type == "stdio" {
		ids := []string{name}
		if disabled {
			ids = []string{}
		}
		v := McpPluginView{ServiceID: name, Label: name, ConnectionStatus: McpStatusConnected, Connectable: false, UsesOAuth: false, Source: "user", ConnectionIDs: ids}
		if disabled {
			v.ConnectionStatus = McpStatusDisabled
			v.SetupHint = strptr("Disabled in settings.")
		}
		return v
	}
	oauth := config.OAuth != nil && *config.OAuth
	state := httpConnectionStatus(HttpStatusOptions{ConnectionID: name, Endpoint: config.URL, UsesOAuth: oauth, BearerTokenEnvVar: config.BearerTokenEnvVar, DeclaredNoAuth: !oauth && config.BearerTokenEnvVar == nil}, creds, records)
	key := mcpCredentialKey(name)
	_, hasRecord := records[name]
	connectable := !state.LoginPending && mcpLoginEligibility(name, nil, &config, nil, recordPtr(records, name), creds.Get(key), false, false).Allowed && (state.Status == McpStatusNotConnected || state.Status == McpStatusError)
	var add *bool
	if !state.LoginPending && !disabled && oauth && config.BearerTokenEnvVar == nil && concreteOAuthEndpoint(config.URL) {
		add = boolptr(true)
	}
	ids := []string{name}
	if !hasRecord && (disabled || state.Status == McpStatusError || state.Status == McpStatusNotConnected) {
		ids = []string{}
	}
	status := state.Status
	if disabled {
		status = McpStatusDisabled
	}
	return McpPluginView{ServiceID: name, Label: name, ConnectionStatus: status, Connectable: connectable, AddAccountAllowed: add, LoginPending: truthy(state.LoginPending), UsesOAuth: oauth, Source: "user", ConnectionIDs: ids, SetupHint: state.SetupHint}
}

func BuildPluginViews(in McpBuildViewsInputs) []McpPluginView {
	reserved := map[string]bool{}
	for _, s := range in.Services {
		if s.LegacyBuiltin {
			reserved[s.ServiceID] = true
		}
	}
	users := map[string]McpPluginView{}
	for name, c := range in.UserServers {
		if !reserved[name] {
			users[name] = userServerView(name, c, in.Credentials, in.Records)
		}
	}
	views := make([]McpPluginView, 0, len(in.Services)+len(users))
	for _, s := range in.Services {
		if !s.LegacyBuiltin {
			if _, ok := users[s.ServiceID]; ok {
				continue
			}
		}
		var cfg *McpServerConfig
		if c, ok := in.UserServers[s.ServiceID]; ok {
			cfg = &c
		}
		views = append(views, catalogServiceView(s, in.Credentials, in.Records, cfg, in.CatalogAvailable))
	}
	for _, v := range users {
		views = append(views, v)
	}
	rank := func(v McpPluginView) int {
		switch {
		case v.ConnectionStatus == McpStatusConnected:
			return 0
		case v.LoginPending != nil && *v.LoginPending:
			return 1
		case v.ConnectionStatus == McpStatusPending:
			return 2
		case v.Connectable:
			return 3
		case len(v.ConnectionIDs) > 0:
			return 4
		default:
			return 5
		}
	}
	sort.Slice(views, func(i, j int) bool {
		a, b := rank(views[i]), rank(views[j])
		if a != b {
			return a < b
		}
		x, y := strings.ToLower(views[i].Label), strings.ToLower(views[j].Label)
		if x != y {
			return x < y
		}
		return views[i].ServiceID < views[j].ServiceID
	})
	return views
}

func FilterPluginViewsByStatus(v []McpPluginView, status string) []McpPluginView {
	out := []McpPluginView{}
	for _, x := range v {
		if x.ConnectionStatus.AsString() == status {
			out = append(out, x)
		}
	}
	return out
}
func SearchPluginViews(v []McpPluginView, q string, limit int) []McpPluginView {
	if limit <= 0 {
		return []McpPluginView{}
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	out := []McpPluginView{}
	for _, x := range v {
		if needle == "" || pluginViewContains(x, needle) {
			out = append(out, x)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func pluginViewContains(v McpPluginView, q string) bool {
	fields := []string{v.ServiceID, v.Label, pointerValue(v.Category), pointerValue(v.Description), pointerValue(v.Publisher), pointerValue(v.DocsURL)}
	fields = append(fields, v.Aliases...)
	fields = append(fields, v.ConnectionIDs...)
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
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
	i, e := strconv.Atoi(*c)
	if e != nil {
		return 0, fmt.Errorf("mcp.list_plugins received an invalid cursor")
	}
	return i, nil
}
func PagePluginViews(v []McpPluginView, cursor, limit int) ([]McpPluginView, *string) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(v) || limit <= 0 {
		return []McpPluginView{}, nil
	}
	end := cursor + limit
	if end > len(v) {
		end = len(v)
	}
	var next *string
	if cursor+limit < len(v) {
		next = strptr(strconv.Itoa(cursor + limit))
	}
	return v[cursor:end], next
}

func BuildConnectionViews(in McpBuildViewsInputs, acp []McpAcpServerRow) []McpConnectionView {
	reserved := map[string]bool{}
	for _, s := range in.Services {
		if s.LegacyBuiltin {
			reserved[s.ServiceID] = true
		}
	}
	connected := map[string]bool{}
	out := []McpConnectionView{}
	for _, s := range in.Services {
		var cfg *McpServerConfig
		if c, ok := in.UserServers[s.ServiceID]; ok {
			cfg = &c
		}
		own := reservedMcpOwnership(&s, cfg)
		p := catalogServiceView(s, in.Credentials, in.Records, cfg, in.CatalogAvailable)
		if len(p.ConnectionIDs) == 0 {
			if own.Kind != "canonical" {
				status := McpStatusError
				if own.Kind == "disabled" {
					status = McpStatusDisabled
				}
				out = append(out, McpConnectionView{ConnectionID: s.ServiceID, ServiceID: strptr(s.ServiceID), Label: s.Label, Status: status, UsesOAuth: p.UsesOAuth, Transport: "http", Source: "catalog", SetupHint: ownershipHint(own)})
			}
			continue
		}
		for _, a := range accountStatesFor(s, in.Credentials, in.Records) {
			connected[a.ConnectionID] = true
			label := s.Label
			if a.ConnectionID != s.ServiceID {
				label += " (" + a.ConnectionID + ")"
			}
			status := a.Status
			if own.Kind == "disabled" {
				status = McpStatusDisabled
			} else if own.Kind == "conflict" {
				status = McpStatusError
			} else if status == McpStatusSetupRequired {
				status = McpStatusNotConnected
			}
			out = append(out, McpConnectionView{ConnectionID: a.ConnectionID, ServiceID: strptr(s.ServiceID), Label: label, Status: status, UsesOAuth: p.UsesOAuth, Transport: "http", LoginPending: truthy(a.LoginPending), Source: "catalog", SetupHint: firstString(ownershipHint(own), a.SetupHint)})
		}
	}
	for name, c := range in.UserServers {
		if reserved[name] {
			continue
		}
		p := userServerView(name, c, in.Credentials, in.Records)
		if len(p.ConnectionIDs) == 0 {
			continue
		}
		connected[name] = true
		status := p.ConnectionStatus
		if status == McpStatusSetupRequired {
			status = McpStatusNotConnected
		}
		out = append(out, McpConnectionView{ConnectionID: name, Label: name, Status: status, UsesOAuth: p.UsesOAuth, Transport: c.Type, LoginPending: p.LoginPending, Source: "user", SetupHint: p.SetupHint})
	}
	for _, s := range acp {
		if connected[s.Name] {
			continue
		}
		out = append(out, McpConnectionView{ConnectionID: s.Name, Label: s.Name, Status: McpStatusConnected, Transport: s.Transport, Source: "acp"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectionID < out[j].ConnectionID })
	return out
}

func boolptr(v bool) *bool { return &v }
func truthy(v bool) *bool {
	if v {
		return boolptr(true)
	}
	return nil
}
func pointerValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
func recordPtr(m map[string]McpConnectionRecord, id string) *McpConnectionRecord {
	v, ok := m[id]
	if !ok {
		return nil
	}
	return &v
}
func derefUint(v *uint64) uint64 {
	if v == nil {
		return 0
	}
	return *v
}
func ownershipHint(o ReservedOwnership) *string {
	if o.Kind == "conflict" {
		return strptr(o.Hint)
	}
	return nil
}
func firstString(a, b *string) *string {
	if a != nil {
		return a
	}
	return b
}
