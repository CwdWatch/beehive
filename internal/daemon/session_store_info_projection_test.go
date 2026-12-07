package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionInfoTitleAndModelKeysAreCaseSensitive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"session_info","id":"i","timestamp":"t","name":"correct","Name":"wrong"}` + "\n" +
		`{"type":"model_change","id":"c","timestamp":"t","provider":"p","Provider":"wrong","modelId":"m","ModelId":"wrong"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","Role":"user","provider":"next","Provider":"wrong","model":"next-model","Model":"wrong","timestamp":1,"content":"wrong title"}}` + "\n" +
		`{"type":"message","id":"u","timestamp":"t","Message":{"role":"user","content":"wrong"}}` + "\n" +
		`{"type":"message","id":"v","timestamp":"t","message":{"role":"user","content":"right","Content":"wrong"}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	wantModel := [2]string{"next", "next-model"}
	if !ok || got.Name == nil || *got.Name != "correct" || got.Model == nil || *got.Model != wantModel || got.FirstMessage != "right" {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}

func TestSessionInfoModelChangeRequiresExactKeys(t *testing.T) {
	var acc sessionInfoAccumulator
	if foldSessionInfoLine(&acc, []byte(`{"type":"model_change","id":"m","timestamp":"t","Provider":"p","ModelId":"m"}`)) {
		t.Fatal("accepted model change without exact provider and modelId")
	}
	if !foldSessionInfoLine(&acc, []byte(`{"type":"model_change","id":"m","timestamp":"t","provider":"p","Provider":"wrong","modelId":"m","ModelId":"wrong"}`)) || acc.info.Model == nil || *acc.info.Model != [2]string{"p", "m"} {
		t.Fatalf("model = %v", acc.info.Model)
	}
}

func TestSessionInfoIgnoresUnrelatedCustomType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","customType":42,"message":{"role":"user","timestamp":1,"content":"hello"}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.MessageCount != 1 || got.FirstMessage != "hello" || got.Modified != "1970-01-01T00:00:00.001Z" {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}

func TestSessionInfoRejectsInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []byte(`{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n")
	rows = append(rows, []byte(`{"type":"session_info","id":"i","timestamp":"t","name":"`)...)
	rows = append(rows, 0xff)
	rows = append(rows, []byte("\"}\n")...)
	if err := os.WriteFile(path, rows, 0600); err != nil {
		t.Fatal(err)
	}
	if info, ok := ReadSessionInfo(path); ok {
		t.Fatalf("invalid UTF-8 accepted: %#v", info)
	}
}

// Rust's ScanUsage rejects a null token count and skips the whole message row.
func TestSessionInfoSkipsMessageWithNullUsageCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","provider":"p","model":"model","timestamp":1,"usage":{"input":null}}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.MessageCount != 0 || got.Model != nil || got.Modified != "2026-01-01T00:00:00.000Z" || got.Usage != nil {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}

func TestSessionInfoLatestHeaderClearsOmittedDepth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","rlmDepth":3}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"user","timestamp":1}}` + "\n" +
		`{"type":"session","id":"s","timestamp":"2026-01-02T00:00:00.000Z","cwd":"/work"}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadSessionInfo(path)
	if !ok || got.RLMDepth != 0 {
		t.Fatalf("info = %#v, ok = %v", got, ok)
	}
}

func TestSessionInfoUsageMatchesFullReadWithCaseSensitiveUsageKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","timestamp":1,"usage":{"input":10,"Input":90,"cacheRead":3,"CacheWrite":40,"cost":{"total":1.5,"Total":9}}}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	full := ownUsageSummaryOf(runtimeEntries(store.Entries))
	want := &SessionUsageSummary{InputTokens: 13, Cost: 1.5, CostBreakdown: &UsageCost{Total: 1.5}}
	if full == nil || full.InputTokens != want.InputTokens || full.OutputTokens != want.OutputTokens || full.Cost != want.Cost || *full.CostBreakdown != *want.CostBreakdown {
		t.Fatalf("full read usage = %#v, want %#v", full, want)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.Usage == nil || info.Usage.InputTokens != full.InputTokens || info.Usage.OutputTokens != full.OutputTokens || info.Usage.Cost != full.Cost || *info.Usage.CostBreakdown != *full.CostBreakdown {
		t.Fatalf("listing usage = %#v, full read = %#v", info.Usage, full)
	}
}
