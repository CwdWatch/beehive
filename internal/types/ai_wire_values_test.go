package types

import (
	"encoding/json"
	"testing"
)

func TestAIEnumWireValues(t *testing.T) {
	var reason StopReason
	if err := json.Unmarshal([]byte(`"tool_calls"`), &reason); err != nil || reason != StopReasonToolUse {
		t.Fatalf("reason=%q err=%v", reason, err)
	}
	encoded, err := json.Marshal(reason)
	if err != nil || string(encoded) != `"toolUse"` {
		t.Fatalf("encoded=%s err=%v", encoded, err)
	}
	var input ModelInput
	if err = json.Unmarshal([]byte(`"audio"`), &input); err != nil || input != ModelInputAudio {
		t.Fatalf("audio input rejected: %q %v", input, err)
	}
	if err = json.Unmarshal([]byte(`"smell"`), &input); err == nil {
		t.Fatal("accepted unknown model input")
	}
	var provider KnownProvider
	if err = json.Unmarshal([]byte(`"orcarouter"`), &provider); err != nil || provider != KnownProviderOrcarouter {
		t.Fatalf("provider=%q err=%v", provider, err)
	}
	var levels map[ModelThinkingLevel]*string
	if err = json.Unmarshal([]byte(`{"high":"high"}`), &levels); err != nil || levels[ThinkingLevelHigh] == nil {
		t.Fatalf("levels=%v err=%v", levels, err)
	}
	if err = json.Unmarshal([]byte(`{"ultra":"x"}`), &levels); err == nil {
		t.Fatal("accepted unknown thinking level map key")
	}
}

func TestDiagnosticCodeRestrictsStringOrNumber(t *testing.T) {
	for _, raw := range []string{`"E42"`, `42`} {
		var code DiagnosticCode
		if err := json.Unmarshal([]byte(raw), &code); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		encoded, err := json.Marshal(code)
		if err != nil || string(encoded) != raw {
			t.Fatalf("round trip %s -> %s (%v)", raw, encoded, err)
		}
	}
	var code DiagnosticCode
	if err := json.Unmarshal([]byte(`true`), &code); err == nil {
		t.Fatal("accepted bool diagnostic code")
	}
}

func TestUserContentHelpersReadRawBlocks(t *testing.T) {
	var text, image UserContentBlock
	if err := json.Unmarshal([]byte(`{"type":"future","text":"hello"}`), &text); err != nil {
		t.Fatal(err)
	}
	if got, ok := text.TextValue(); !ok || got != "hello" {
		t.Fatalf("text=(%q,%v)", got, ok)
	}
	if err := json.Unmarshal([]byte(`{"type":"future","data":"eA==","mimeType":"image/png"}`), &image); err != nil {
		t.Fatal(err)
	}
	if data, mime, ok := image.ImageValue(); !ok || data != "eA==" || mime != "image/png" {
		t.Fatalf("image=(%q,%q,%v)", data, mime, ok)
	}
}

func TestRawImageFieldsRequireStrings(t *testing.T) {
	for _, raw := range []string{
		`{"type":"future","data":null,"mimeType":"image/png"}`,
		`{"type":"future","data":"eA==","mimeType":null}`,
	} {
		var block UserContentBlock
		if err := json.Unmarshal([]byte(raw), &block); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := block.ImageValue(); ok {
			t.Fatalf("accepted non-string image field: %s", raw)
		}
	}
}

func TestMalformedVideoRemainsRaw(t *testing.T) {
	const raw = `{"type":"video","data":null,"mimeType":"video/mp4","text":"fallback"}`
	var block UserContentBlock
	if err := json.Unmarshal([]byte(raw), &block); err != nil {
		t.Fatal(err)
	}
	if text, ok := block.TextValue(); !ok || text != "fallback" {
		t.Fatalf("raw text=(%q,%v)", text, ok)
	}
	encoded, err := json.Marshal(block)
	if err != nil || string(encoded) != raw {
		t.Fatalf("round trip=%s err=%v", encoded, err)
	}
}

func TestKnownVideoBlocksAreNotRawTextOrImageBlocks(t *testing.T) {
	var video UserContentBlock
	if err := json.Unmarshal([]byte(`{"type":"video","text":"hidden","data":"eA==","mimeType":"video/mp4"}`), &video); err != nil {
		t.Fatal(err)
	}
	if _, ok := video.TextValue(); ok {
		t.Fatal("video block exposed text as a raw block")
	}
	if _, _, ok := video.ImageValue(); ok {
		t.Fatal("video block exposed image data as an image block")
	}
}
