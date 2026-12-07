package core

import "testing"

func TestReloadAuthStorageDoesNotRefreshCatalog(t *testing.T) {
	calls := 0
	servers := map[string]McpServerConfig{"first": {Type: "stdio"}}
	manager := NewMCPManager(MCPManagerOptions{
		GetUserServers: func() map[string]McpServerConfig { return servers },
		RemoteSource:   func() *PluginsCatalog { calls++; return nil },
	})
	servers = map[string]McpServerConfig{"second": {Type: "stdio"}}
	if err := manager.ReloadAuthStorage(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("reload fetched catalog %d times, want initial fetch only", calls)
	}
	if _, ok := manager.integrations["first"]; !ok {
		t.Fatal("reload replaced resolved integrations")
	}
	if _, ok := manager.integrations["second"]; ok {
		t.Fatal("reload refreshed user servers")
	}
}
