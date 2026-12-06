package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestAcpConnectionDescriptorShape(t *testing.T) {
	configs := []AcpMcpServerConfig{
		{Type: "stdio", Name: "local", Command: "unused"},
		{Type: "http", Name: "remote", URL: "https://example.test/mcp"},
	}
	views := BuildConnectionViews(McpBuildViewsInputs{}, AcpServerRowsFromConfigs(configs))
	raw, err := json.Marshal(views)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`[
      {"connectionId":"local","serviceId":null,"label":"local","status":"connected","usesOauth":false,"transport":"stdio","loginPending":null,"source":"acp","setupHint":null},
      {"connectionId":"remote","serviceId":null,"label":"remote","status":"connected","usesOauth":false,"transport":"http","loginPending":null,"source":"acp","setupHint":null}
    ]`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("descriptors = %s", raw)
	}
}
