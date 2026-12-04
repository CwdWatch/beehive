package daemon

import "testing"

func TestChildStatusNoticeCapabilityIsSingleUse(t *testing.T) {
	capability := MintChildStatusNoticeCapability()
	if !ConsumeChildStatusNoticeCapability(capability) || ConsumeChildStatusNoticeCapability(capability) {
		t.Fatal("capability must be consumed exactly once")
	}
	if ConsumeChildStatusNoticeCapability("") {
		t.Fatal("empty capability must not authenticate")
	}
}
func TestReservedChildStatusKindsAreExact(t *testing.T) {
	if !IsReservedChildStatusCustomType(map[string]any{"customType": RLMChildTerminalNoticeCustomType}) {
		t.Fatal("expected reserved kind")
	}
	if IsReservedChildStatusCustomType(map[string]any{"customType": RLMChildTerminalNoticeCustomType + "_v2"}) {
		t.Fatal("lookalike must not be reserved")
	}
}
