package cli

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProbeHelloDecodesFieldsIndependently(t *testing.T) {
	var got ProbeResult
	decodeProbeHello(&got, json.RawMessage(`{"appVersion":"1.2.3","protocol":{"version":7},"schemaId":"schema","supervisorPid":"invalid","runtime":{"launcherPath":4,"entrypointPath":"/bin/beehive","buildId":"build"}}`))
	version, schema, build, path := "1.2.3", "schema", "build", "/bin/beehive"
	protocol := uint64(7)
	want := ProbeResult{Version: &version, ProtocolVersion: &protocol, SchemaID: &schema, BuildID: &build, ExecutablePath: &path}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestProbeSessionCountRequiresArray(t *testing.T) {
	cases := []struct {
		response string
		want     *int
	}{
		{`{"success":true,"data":{}}`, nil},
		{`{"success":true,"data":{"sessions":null}}`, nil},
		{`{"success":true,"data":{"sessions":[]}}`, new(int)},
		{`{"success":false,"data":{"sessions":[]}}`, nil},
	}
	for _, tc := range cases {
		if got := decodeProbeSessionCount(json.RawMessage(tc.response)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.response, got, tc.want)
		}
	}
}
