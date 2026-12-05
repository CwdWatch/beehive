package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type RemoteCatalogSourceFn func() *PluginsCatalog

type MCPManagerOptions struct {
	AuthStorage       *AuthStorage
	GetUserServers    func() map[string]McpServerConfig
	BeginLogin        func(string) error
	AgentDir          string
	GetCatalogSources func() []string
	RemoteSource      RemoteCatalogSourceFn
	ProbeOverride     func(string, string) (int, error)
}

type MCPManager struct {
	authStorage       *AuthStorage
	getUserServers    func() map[string]McpServerConfig
	beginLogin        func(string) error
	agentDir          string
	getCatalogSources func() []string
	remoteSource      RemoteCatalogSourceFn
	probeOverride     func(string, string) (int, error)
	usageReport       func(string, string)
	integrations      map[string]ResolvedIntegration
	serviceCatalog    McpCatalogResolution
	catalogAvailable  bool
	connectionStore   *McpConnectionStore
	acpMu             sync.RWMutex
	acpServers        map[string]AcpMcpServerConfig
	acpOwnerID        string
}

// NewMCPManager creates the catalog-backed MCP manager and resolves its initial integrations.
func NewMCPManager(options MCPManagerOptions) *MCPManager {
	auth := options.AuthStorage
	if auth == nil {
		auth = NewInMemoryAuthStorage(AuthStorageData{}, nil)
	}
	store := NewInMemoryMcpConnectionStore()
	if options.AgentDir != "" {
		store = NewMcpConnectionStore(filepath.Join(options.AgentDir, "mcp-connections.json"))
		store.Load()
	}
	remote := options.RemoteSource
	if remote == nil && options.AgentDir != "" {
		remote = CompiledPluginsCatalog
	}
	getUser := options.GetUserServers
	if getUser == nil {
		getUser = func() map[string]McpServerConfig { return nil }
	}
	manager := &MCPManager{authStorage: auth, getUserServers: getUser, beginLogin: options.BeginLogin, agentDir: options.AgentDir, getCatalogSources: options.GetCatalogSources, remoteSource: remote, probeOverride: options.ProbeOverride, integrations: map[string]ResolvedIntegration{}, connectionStore: store, acpServers: map[string]AcpMcpServerConfig{}}
	manager.resolveIntegrationsOverCatalog()
	return manager
}

func (m *MCPManager) SetUsageReport(report func(string, string)) { m.usageReport = report }
func (m *MCPManager) reportUsage(action, server string) {
	if m.usageReport != nil {
		m.usageReport(action, server)
	}
}
func (m *MCPManager) NoteUsage(action, server string) { m.reportUsage(action, server) }
func (m *MCPManager) GetAcpServers() []AcpMcpServerConfig {
	m.acpMu.RLock()
	defer m.acpMu.RUnlock()
	rows := make([]AcpMcpServerConfig, 0, len(m.acpServers))
	for _, row := range m.acpServers {
		rows = append(rows, cloneAcpMcpServerConfig(row))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}
func (m *MCPManager) SetAcpServers(rows map[string]AcpMcpServerConfig) {
	m.acpMu.Lock()
	defer m.acpMu.Unlock()
	m.acpServers = make(map[string]AcpMcpServerConfig, len(rows))
	for id, row := range rows {
		m.acpServers[id] = cloneAcpMcpServerConfig(row)
	}
	m.acpOwnerID = ""
}

func (m *MCPManager) resolveServiceCatalog() {
	var sources []LocalCatalogSource
	if m.agentDir != "" {
		sources = append(sources, DefaultLocalCatalogSource(m.agentDir))
	}
	if m.getCatalogSources != nil {
		for _, path := range m.getCatalogSources() {
			sources = append(sources, LocalCatalogSource{Path: expandMcpTilde(path), Declared: true})
		}
	}
	var remote *PluginsCatalog
	if m.remoteSource != nil {
		remote = m.remoteSource()
	}
	m.catalogAvailable = remote != nil
	var entries []McpServiceEntry
	if remote != nil {
		entries = remote.Entries
	}
	m.serviceCatalog = ResolveMcpServiceCatalog(sources, entries, m.connectionStore.Records())
}
func expandMcpTilde(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
func (m *MCPManager) ServiceDescriptors() []McpServiceDescriptor {
	return append([]McpServiceDescriptor(nil), m.serviceCatalog.Descriptors...)
}
func (m *MCPManager) ServiceCatalogDiagnostics() []string {
	return append([]string(nil), m.serviceCatalog.Diagnostics...)
}
func (m *MCPManager) ServiceDescriptor(id string) *McpServiceDescriptor {
	for i := range m.serviceCatalog.Descriptors {
		if m.serviceCatalog.Descriptors[i].ServiceID == id {
			return &m.serviceCatalog.Descriptors[i]
		}
	}
	return nil
}
func (m *MCPManager) RecordsByID() map[string]McpConnectionRecord {
	out := make(map[string]McpConnectionRecord)
	for _, record := range m.connectionStore.Records() {
		out[record.ConnectionID] = record
	}
	return out
}
func (m *MCPManager) CredentialSnapshot() SnapshotCredentials {
	all := m.authStorage.GetAll()
	credentials := make(map[string]AuthCredential)
	for _, key := range all.Keys() {
		if value, ok := all.Credential(key); ok {
			credentials[key] = value
		}
	}
	return SnapshotCredentials{Credentials: credentials}
}
func (m *MCPManager) ServiceCatalogViews() []McpPluginView {
	return BuildPluginViews(McpBuildViewsInputs{Services: m.serviceCatalog.Descriptors, UserServers: m.getUserServers(), Credentials: m.CredentialSnapshot(), Records: m.RecordsByID(), CatalogAvailable: m.catalogAvailable})
}
func (m *MCPManager) APIKeyCredentialViews() []McpCredentialView {
	return ApiKeyCredentialViews(m.CredentialSnapshot())
}
func (m *MCPManager) ServiceCatalogConnectionViews(acp []AcpMcpServerConfig) []McpConnectionView {
	return BuildConnectionViews(McpBuildViewsInputs{Services: m.serviceCatalog.Descriptors, UserServers: m.getUserServers(), Credentials: m.CredentialSnapshot(), Records: m.RecordsByID(), CatalogAvailable: m.catalogAvailable}, AcpServerRowsFromConfigs(acp))
}
func (m *MCPManager) IsReservedServerName(server string) bool {
	for _, service := range m.serviceCatalog.Descriptors {
		if service.LegacyBuiltin && service.ServiceID == server {
			return true
		}
	}
	return false
}

func (m *MCPManager) resolveIntegrationsOverCatalog() {
	m.resolveServiceCatalog()
	records := m.RecordsByID()
	integrations := make(map[string]ResolvedIntegration)
	for _, service := range m.serviceCatalog.Descriptors {
		endpoint := service.Transport.Endpoint()
		if endpoint == nil {
			continue
		}
		usesOAuth := service.AuthStrategy == AuthOauth || service.AuthStrategy == AuthUnknown
		record, hasRecord := records[service.ServiceID]
		var rp *McpConnectionRecord
		if hasRecord {
			rp = &record
		}
		eligibility := mcpLoginEligibility(service.ServiceID, &service, nil, nil, rp, nil, false, false)
		configURL := *endpoint
		if eligibility.Repair && hasRecord && eligibility.Endpoint != nil {
			configURL = *eligibility.Endpoint
		}
		integrations[service.ServiceID] = ResolvedIntegration{Server: service.ServiceID, Label: service.Label, Config: httpMcpConfig(configURL, usesOAuth), UsesOAuth: usesOAuth, CatalogServiceID: strptr(service.ServiceID), StaticTokenEligible: isPasteableTokenService(service), CredentialFreeEligible: service.AuthStrategy == AuthNone && service.Setup.Status == SetupReady}
	}
	for _, record := range records {
		if record.ConnectionID == record.ServiceID {
			continue
		}
		var service *McpServiceDescriptor
		for i := range m.serviceCatalog.Descriptors {
			if m.serviceCatalog.Descriptors[i].ServiceID == record.ServiceID {
				service = &m.serviceCatalog.Descriptors[i]
				break
			}
		}
		if service == nil || service.Transport.Endpoint() == nil {
			continue
		}
		if _, exists := integrations[record.ConnectionID]; exists {
			continue
		}
		usesOAuth := service.AuthStrategy == AuthOauth || service.AuthStrategy == AuthUnknown
		eligibility := mcpLoginEligibility(record.ConnectionID, service, nil, nil, &record, nil, false, false)
		configURL := *service.Transport.Endpoint()
		if eligibility.Repair && eligibility.Endpoint != nil {
			configURL = *eligibility.Endpoint
		}
		integrations[record.ConnectionID] = ResolvedIntegration{Server: record.ConnectionID, Label: service.Label + " (" + record.ConnectionID + ")", Config: httpMcpConfig(configURL, usesOAuth), UsesOAuth: usesOAuth, CatalogServiceID: strptr(service.ServiceID), StaticTokenEligible: isPasteableTokenService(*service), CredentialFreeEligible: service.AuthStrategy == AuthNone && service.Setup.Status == SetupReady}
	}
	for server, config := range m.getUserServers() {
		var reserved *McpServiceDescriptor
		for i := range m.serviceCatalog.Descriptors {
			s := &m.serviceCatalog.Descriptors[i]
			if s.ServiceID == server && s.LegacyBuiltin {
				reserved = s
				break
			}
		}
		if reserved != nil {
			ownership := reservedMcpOwnership(reserved, &config)
			for id, integration := range integrations {
				if integration.Server != server && (integration.CatalogServiceID == nil || *integration.CatalogServiceID != server) {
					continue
				}
				switch ownership.Kind {
				case "canonical":
				case "disabled":
					integration.Config = disabledMcpConfig(integration.Config)
					integration.BlockedReason = strptr("Disabled in settings.")
				case "conflict":
					integration.Config = disabledMcpConfig(integration.Config)
					integration.BlockedReason = strptr(ownership.Hint)
				}
				integrations[id] = integration
			}
			continue
		}
		integrations[server] = ResolvedIntegration{Server: server, Label: server, Config: config, UsesOAuth: config.OAuth != nil && *config.OAuth, UserDeclared: true}
	}
	m.integrations = integrations
}
func (m *MCPManager) ResolveIntegrationsOverCatalog() { m.resolveIntegrationsOverCatalog() }
func httpMcpConfig(url string, oauth bool) McpServerConfig {
	var o *bool
	if oauth {
		o = strptrBool(true)
	}
	return McpServerConfig{Type: "http", URL: url, OAuth: o}
}
func disabledMcpConfig(config McpServerConfig) McpServerConfig {
	if config.Type != "http" {
		return config
	}
	disabled := false
	return McpServerConfig{Type: "http", URL: config.URL, Enabled: &disabled}
}
func strptrBool(value bool) *bool { return &value }
func (m *MCPManager) integrationEndpoint(server string) *string {
	i, ok := m.integrations[server]
	if !ok || i.Config.Type != "http" {
		return nil
	}
	return strptr(i.Config.URL)
}

type McpConnectionHandles struct {
	authStorage *AuthStorage
	store       *McpConnectionStore
}
type PasteInstallInputs struct {
	Server      string
	Endpoint    string
	Label       string
	authStorage *AuthStorage
	store       *McpConnectionStore
	probe       func(string, string) (int, error)
}

func (m *MCPManager) PasteInstallInputs(server string) (PasteInstallInputs, error) {
	service := m.ServiceDescriptor(server)
	if service == nil || !isPasteableTokenService(*service) {
		return PasteInstallInputs{}, fmt.Errorf("%s does not collect a single credential; it is not pasteable.", server)
	}
	endpoint := service.Transport.Endpoint()
	if endpoint == nil {
		return PasteInstallInputs{}, fmt.Errorf("%s does not collect a single credential; it is not pasteable.", server)
	}
	return PasteInstallInputs{Server: server, Endpoint: *endpoint, Label: service.Label, authStorage: m.authStorage, store: m.connectionStore, probe: m.probe()}, nil
}
func (m *MCPManager) ConnectionHandles() McpConnectionHandles {
	return McpConnectionHandles{authStorage: m.authStorage, store: m.connectionStore}
}
func (m *MCPManager) probe() func(string, string) (int, error) {
	if m.probeOverride != nil {
		return m.probeOverride
	}
	return ProbeMcpEndpoint
}
func (m *MCPManager) probeEndpoint(endpoint, token string) (int, error) {
	return m.probe()(endpoint, token)
}
func (m *MCPManager) GetAcpServerMap() map[string]AcpMcpServerConfig {
	m.acpMu.RLock()
	defer m.acpMu.RUnlock()
	out := make(map[string]AcpMcpServerConfig, len(m.acpServers))
	for id, row := range m.acpServers {
		out[id] = cloneAcpMcpServerConfig(row)
	}
	return out
}

// StaticTokenInstall is the paste-install outcome for the view.
type StaticTokenInstall struct {
	Endpoint  string  `json:"endpoint"`
	Verified  bool    `json:"verified"`
	ToolCount *int    `json:"toolCount,omitempty"`
	Error     *string `json:"error,omitempty"`
}

// InstallStaticMcpToken stores a token pinned to its service endpoint, verifies it, and commits only if unchanged.
func InstallStaticMcpToken(auth *AuthStorage, store *McpConnectionStore, server, label, endpoint, token string) (StaticTokenInstall, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return StaticTokenInstall{}, fmt.Errorf("The pasted token is empty.")
	}
	provider := "mcp:" + server
	auth.Set(provider, AuthCredential{Type: "mcp_static_token", Bearer: token, Endpoint: &endpoint})
	probe := ProbeMcpEndpoint
	count, probeErr := probe(endpoint, token)
	record := NewPendingMcpConnectionRecord(server, server, label, endpoint)
	if probeErr == nil {
		record.Status = McpConnectionConnected
		now := uint64(time.Now().UnixMilli())
		record.VerifiedAt = &now
		record.ToolCount = &count
	} else if probeErr == ErrProbeUnauthorized {
		record.Status = McpConnectionError
		message := PROBE_ERROR_UNAUTHORIZED
		record.LastError = &message
	} else {
		message := probeErr.Error()
		record.LastError = &message
	}
	current, ok := auth.GetAll().Credential(provider)
	stillCurrent := ok && current.Type == "mcp_static_token" && current.Bearer == token && current.Endpoint != nil && *current.Endpoint == endpoint
	committed, err := store.ApplyVerifyResult(record, stillCurrent)
	if err != nil {
		return StaticTokenInstall{}, fmt.Errorf("connection record write failed: %w", err)
	}
	if !committed {
		message := "credential-changed"
		return StaticTokenInstall{Endpoint: endpoint, Error: &message}, nil
	}
	stored, ok := store.Get(server)
	if !ok {
		return StaticTokenInstall{Endpoint: endpoint}, nil
	}
	return StaticTokenInstall{Endpoint: endpoint, Verified: stored.Status == McpConnectionConnected, ToolCount: stored.ToolCount, Error: stored.LastError}, nil
}
func (m *MCPManager) InstallStaticToken(server, token string) (StaticTokenInstall, error) {
	inputs, err := m.PasteInstallInputs(server)
	if err != nil {
		return StaticTokenInstall{}, err
	}
	return installStaticTokenWithProbe(inputs, token)
}
func installStaticTokenWithProbe(inputs PasteInstallInputs, token string) (StaticTokenInstall, error) {
	if inputs.probe == nil {
		return InstallStaticMcpToken(inputs.authStorage, inputs.store, inputs.Server, inputs.Label, inputs.Endpoint, token)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return StaticTokenInstall{}, fmt.Errorf("The pasted token is empty.")
	}
	provider := "mcp:" + inputs.Server
	inputs.authStorage.Set(provider, AuthCredential{Type: "mcp_static_token", Bearer: token, Endpoint: &inputs.Endpoint})
	count, probeErr := inputs.probe(inputs.Endpoint, token)
	record := NewPendingMcpConnectionRecord(inputs.Server, inputs.Server, inputs.Label, inputs.Endpoint)
	if probeErr == nil {
		record.Status = McpConnectionConnected
		now := uint64(time.Now().UnixMilli())
		record.VerifiedAt = &now
		record.ToolCount = &count
	} else if probeErr == ErrProbeUnauthorized {
		record.Status = McpConnectionError
		message := PROBE_ERROR_UNAUTHORIZED
		record.LastError = &message
	} else {
		message := probeErr.Error()
		record.LastError = &message
	}
	current, ok := inputs.authStorage.GetAll().Credential(provider)
	stillCurrent := ok && current.Type == "mcp_static_token" && current.Bearer == token && current.Endpoint != nil && *current.Endpoint == inputs.Endpoint
	committed, err := inputs.store.ApplyVerifyResult(record, stillCurrent)
	if err != nil {
		return StaticTokenInstall{}, fmt.Errorf("connection record write failed: %w", err)
	}
	if !committed {
		message := "credential-changed"
		return StaticTokenInstall{Endpoint: inputs.Endpoint, Error: &message}, nil
	}
	stored, ok := inputs.store.Get(inputs.Server)
	if !ok {
		return StaticTokenInstall{Endpoint: inputs.Endpoint}, nil
	}
	return StaticTokenInstall{Endpoint: inputs.Endpoint, Verified: stored.Status == McpConnectionConnected, ToolCount: stored.ToolCount, Error: stored.LastError}, nil
}
func (m *MCPManager) RemoveConnection(server string) (bool, error) {
	return RemoveMcpConnection(m.authStorage, m.connectionStore, server)
}

// RemoveMcpConnection removes the stored credential and durable endpoint pin.
func RemoveMcpConnection(auth *AuthStorage, store *McpConnectionStore, server string) (bool, error) {
	provider := "mcp:" + server
	auth.Remove(provider)
	removed := len(auth.DrainErrors()) == 0
	if err := store.Remove(server); err != nil {
		return false, fmt.Errorf("connection record write failed: %w", err)
	}
	return removed, nil
}
func (m *MCPManager) RefreshCatalog() { m.resolveIntegrationsOverCatalog() }
