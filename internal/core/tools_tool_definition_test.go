package core

import (
	"encoding/json"
	"testing"
)

func TestToolContentBlockRequiredFields(t *testing.T) {
	cases := []struct {
		block ToolContentBlock
		want  string
	}{
		{TextBlock(""), `{"type":"text","text":""}`},
		{ToolContentBlock{Type: "image"}, `{"type":"image","data":"","mimeType":""}`},
		{ToolContentBlock{Type: "video"}, `{"type":"video","data":"","mimeType":""}`},
	}
	for _, tc := range cases {
		got, err := json.Marshal(tc.block)
		if err != nil || string(got) != tc.want {
			t.Errorf("Marshal(%+v) = %s, %v; want %s", tc.block, got, err, tc.want)
		}
	}
}
