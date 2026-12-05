package telemetry

import "testing"

func TestToolCategoryFromToolNameUsesASCIIFirstSeparator(t *testing.T) {
	tests := []struct {
		name string
		want ToolCategory
	}{
		{"BASH:extra_under", ToolCategoryBash},
		{"python_repl", ToolCategoryIpython},
		{"_bash", ToolCategoryUnknown},
		{":mcp", ToolCategoryUnknown},
		{"read::extra", ToolCategoryRead},
		{"ÄDIT", ToolCategoryCustom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ToolCategoryFromToolName(tt.name); got != tt.want {
				t.Fatalf("ToolCategoryFromToolName(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}
