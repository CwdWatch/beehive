package core

import (
	"reflect"
	"testing"
)

func TestRecentMessageTextsNewestFirst(t *testing.T) {
	tests := []struct {
		name        string
		texts, want []string
	}{
		{"empty", nil, nil},
		{"short", []string{"a", "b"}, []string{"b", "a"}},
		{"exact", []string{"a", "b", "c", "d"}, []string{"d", "c", "b", "a"}},
		{"long", []string{"a", "b", "c", "d", "e", "f"}, []string{"f", "e", "d", "c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := recentMessageTextsNewestFirst(tt.texts); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
