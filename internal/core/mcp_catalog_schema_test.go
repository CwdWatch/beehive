package core

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/csmoke66/beehive"
)

const validCatalog = `{"version":2,"counts":{},"entries":[{"server":"example","service":"example","label":"Example","url":"https://example.com/mcp","aliases":[],"transport":{"type":"http","url":"https://example.com/mcp"},"auth":{"strategy":"oauth","clientRegistration":"dynamic"},"setup":{"status":"ready","readiness":"prime-restricted"},"verification":{"status":"metadata-reviewed"},"legacyBuiltin":false,"provenance":[{"source":"prime"}]}]}`

func TestParsePluginsCatalogRequiresEnvelopeCountsAndEntries(t *testing.T) {
	for _, payload := range []string{
		`{"version":2,"entries":[]}`,
		`{"version":2,"counts":null,"entries":[]}`,
		`{"version":2,"counts":{}}`,
		`{"version":2,"counts":{},"entries":null}`,
	} {
		if _, err := ParsePluginsCatalog([]byte(payload)); err == nil {
			t.Errorf("accepted incomplete envelope %s", payload)
		}
	}
	if _, err := ParsePluginsCatalog([]byte(`{"version":2,"counts":{},"entries":[]}`)); err != nil {
		t.Fatalf("valid empty catalog rejected: %v", err)
	}
}

func TestParsePluginsCatalogStdioRequiresURLString(t *testing.T) {
	base := strings.Replace(validCatalog, `"transport":{"type":"http","url":"https://example.com/mcp"}`, `"transport":{"type":"stdio","servers":[{"name":"example","command":"example"}]}`, 1)
	for _, tc := range []struct {
		name, field string
		valid       bool
	}{
		{"empty", `"url":"",`, true},
		{"missing", "", false},
		{"null", `"url":null,`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := strings.Replace(base, `"url":"https://example.com/mcp",`, tc.field, 1)
			_, err := ParsePluginsCatalog([]byte(payload))
			if (err == nil) != tc.valid {
				t.Fatalf("parse error = %v, valid = %v", err, tc.valid)
			}
		})
	}
}

func TestParsePluginsCatalogAliasArrays(t *testing.T) {
	if _, err := ParsePluginsCatalog([]byte(validCatalog)); err != nil {
		t.Fatalf("empty aliases rejected: %v", err)
	}
	for _, replacement := range []string{`"aliases":null,`, `"aliases":[null],`, ""} {
		payload := strings.Replace(validCatalog, `"aliases":[],`, replacement, 1)
		if _, err := ParsePluginsCatalog([]byte(payload)); err == nil {
			t.Errorf("accepted invalid aliases: %s", replacement)
		}
	}
}

func TestParsePluginsCatalogRequiresExplicitBooleans(t *testing.T) {
	withField := strings.Replace(validCatalog, `"status":"ready","readiness"`, `"status":"ready","fields":[{"id":"key","label":"Key","required":false}],"readiness"`, 1)
	for _, field := range []struct{ payload, key string }{
		{validCatalog, `"legacyBuiltin":false`},
		{withField, `"required":false`},
	} {
		for _, value := range []string{"true", "false"} {
			payload := strings.Replace(field.payload, field.key, strings.Split(field.key, ":")[0]+":"+value, 1)
			if _, err := ParsePluginsCatalog([]byte(payload)); err != nil {
				t.Errorf("valid boolean %s: %v", payload, err)
			}
		}
		for _, replacement := range []string{"", strings.Split(field.key, ":")[0] + ":null"} {
			payload := strings.Replace(field.payload, field.key, replacement, 1)
			payload = strings.ReplaceAll(payload, ",,", ",")
			payload = strings.ReplaceAll(payload, ",}", "}")
			if _, err := ParsePluginsCatalog([]byte(payload)); err == nil {
				t.Errorf("accepted missing or null boolean: %s", payload)
			}
		}
	}
}

func TestParsePluginsCatalogAcceptsReadOnlyPrimeAliases(t *testing.T) {
	catalog, err := ParsePluginsCatalog([]byte(validCatalog))
	if err != nil {
		t.Fatal(err)
	}
	entry := catalog.Entries[0]
	if entry.Setup.Readiness == nil || *entry.Setup.Readiness != ReadinessBeehiveRestricted || entry.Provenance[0].Source != ProvenanceSource("beehive") {
		t.Fatalf("legacy aliases were not normalized: %#v", entry)
	}
}

func TestParsePluginsCatalogSetupFieldNames(t *testing.T) {
	field := `{"id":"api-key","label":"API key","required":true,"kind":"api-key"}`
	base := strings.Replace(validCatalog, `"status":"ready","readiness"`, `"status":"ready","fields":[`+field+`],"readiness"`, 1)
	for _, tc := range []struct {
		name, field string
		valid       bool
	}{
		{"typed", field, true},
		{"wrong case", strings.Replace(field, `"kind"`, `"Kind"`, 1), false},
		{"duplicate", strings.Replace(field, `"kind":"api-key"`, `"kind":"api-key","kind":"url"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := strings.Replace(base, field, tc.field, 1)
			_, err := ParsePluginsCatalog([]byte(payload))
			if (err == nil) != tc.valid {
				t.Fatalf("parse error = %v, valid = %v", err, tc.valid)
			}
		})
	}
}

func TestMcpSetupStatusRequired(t *testing.T) {
	for _, tc := range []struct {
		input string
		valid bool
	}{
		{`{}`, false},
		{`{"status":null}`, false},
		{`{"status":"bogus"}`, false},
		{`{"status":"ready"}`, true},
		{`{"status":"requires-setup"}`, true},
	} {
		var setup McpServiceSetup
		err := json.Unmarshal([]byte(tc.input), &setup)
		if (err == nil) != tc.valid {
			t.Errorf("unmarshal %s: error = %v, valid = %v", tc.input, err, tc.valid)
		}
	}
}

func TestMcpSetupReadinessJSON(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  string
		valid bool
	}{
		{`{"status":"ready"}`, `{"status":"ready"}`, true},
		{`{"status":"ready","readiness":null}`, `{"status":"ready"}`, true},
		{`{"status":"ready","readiness":"prime-restricted"}`, `{"status":"ready","readiness":"beehive-restricted"}`, true},
		{`{"status":"ready","Readiness":"oauth-ready"}`, "", false},
		{`{"status":"ready","readiness":"oauth-ready","readiness":"unknown"}`, "", false},
		{`{"status":"ready","readiness":"bogus"}`, "", false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			var setup McpServiceSetup
			err := json.Unmarshal([]byte(tc.input), &setup)
			if (err == nil) != tc.valid {
				t.Fatalf("unmarshal error = %v, valid = %v", err, tc.valid)
			}
			if !tc.valid {
				return
			}
			got, err := json.Marshal(setup)
			if err != nil || string(got) != tc.want {
				t.Fatalf("marshal = %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestParsePluginsCatalogRejectsPrivateEndpointsWithoutEchoingURL(t *testing.T) {
	payload := strings.ReplaceAll(validCatalog, "https://example.com/mcp", "https://user:pass@127.0.0.1/mcp?token=secret")
	_, err := ParsePluginsCatalog([]byte(payload))
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "pass") {
		t.Fatalf("ParsePluginsCatalog error = %v, want sanitized endpoint rejection", err)
	}
}

func TestParseShippedMcpCatalogFixture(t *testing.T) {
	payload, err := os.ReadFile("testdata/mcp/plugins-catalog.v2.json")
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := ParsePluginsCatalog(payload)
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Version != 2 || len(catalog.Entries) != 68 {
		t.Fatalf("catalog version/entry count = %d/%d, want 2/68", catalog.Version, len(catalog.Entries))
	}
	if catalog.Counts.Total == nil || *catalog.Counts.Total != uint64(len(catalog.Entries)) {
		t.Fatalf("catalog total count = %#v, want %d", catalog.Counts.Total, len(catalog.Entries))
	}
}

func TestParseEmbeddedMcpCatalog(t *testing.T) {
	catalog, err := ParsePluginsCatalog([]byte(beehive.MCPServiceCatalogJSON))
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Entries) == 0 || catalog.Counts.Total == nil || *catalog.Counts.Total != uint64(len(catalog.Entries)) {
		t.Fatalf("catalog total = %v, entries = %d; want non-empty catalog with matching total", catalog.Counts.Total, len(catalog.Entries))
	}
}

func TestParsePluginsCatalogAcceptsPrimeRestrictedCountAlias(t *testing.T) {
	payload := strings.Replace(validCatalog, `"counts":{}`, `"counts":{"readinessPrimeRestricted":0}`, 1)
	catalog, err := ParsePluginsCatalog([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Counts.ReadinessBeehiveRestricted == nil || *catalog.Counts.ReadinessBeehiveRestricted != 0 {
		t.Fatalf("readiness count = %#v, want aliased zero", catalog.Counts.ReadinessBeehiveRestricted)
	}
}

func TestMcpServiceTransportVariantDecoding(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		valid         bool
	}{
		{"http", `{"type":"http","url":"https://example.com/mcp"}`, true},
		{"sse", `{"type":"sse","url":"https://example.com/mcp"}`, true},
		{"template", `{"type":"http-template","template":"https://example.com/{id}","variables":[{"name":"id","description":"Identifier"}]}`, true},
		{"stdio", `{"type":"stdio","servers":[{"name":"example","command":"example","args":[],"env":{}}]}`, true},
		{"http missing url", `{"type":"http"}`, false},
		{"sse null url", `{"type":"sse","url":null}`, false},
		{"http wrong variant field", `{"type":"http","url":"https://example.com","template":"unused"}`, false},
		{"template missing variables", `{"type":"http-template","template":"example"}`, false},
		{"template missing variable description", `{"type":"http-template","template":"example","variables":[{"name":"id"}]}`, false},
		{"stdio missing server command", `{"type":"stdio","servers":[{"name":"example"}]}`, false},
		{"stdio unknown server field", `{"type":"stdio","servers":[{"name":"example","command":"example","extra":true}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var transport McpServiceTransport
			err := json.Unmarshal([]byte(tc.payload), &transport)
			if (err == nil) != tc.valid {
				t.Fatalf("unmarshal error = %v, valid = %v", err, tc.valid)
			}
		})
	}
}

func TestMcpCatalogTransportRejectsNullStdioValues(t *testing.T) {
	for _, payload := range []string{
		`{"type":"stdio","servers":[{"name":"x","command":"x","args":[null]}]}`,
		`{"type":"stdio","servers":[{"name":"x","command":"x","env":{"KEY":null}}]}`,
	} {
		var transport McpServiceTransport
		if err := json.Unmarshal([]byte(payload), &transport); err == nil {
			t.Errorf("accepted %s", payload)
		}
	}
}

func TestCatalogCountsRejectsDuplicateAliasEvenWhenNull(t *testing.T) {
	for _, counts := range []string{
		`{"readinessPrimeRestricted":null,"readinessBeehiveRestricted":0}`,
		`{"readinessBeehiveRestricted":null,"readinessPrimeRestricted":null}`,
	} {
		payload := strings.Replace(validCatalog, `"counts":{}`, `"counts":`+counts, 1)
		if _, err := ParsePluginsCatalog([]byte(payload)); err == nil {
			t.Errorf("accepted duplicate alias fields: %s", counts)
		}
	}
}
