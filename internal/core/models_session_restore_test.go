package core

import (
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestFindSessionModelRequiresRegistrationAndProviderAuth(t *testing.T) {
	model := types.Model{Provider: "provider", ID: "model"}
	unauthenticated := NewModelRegistry([]types.Model{model}, nil)
	if got := FindSessionModel(unauthenticated, model.Provider, model.ID); got != nil {
		t.Fatalf("unauthenticated model restored: %#v", got)
	}

	registered := NewModelRegistry([]types.Model{model}, []string{model.Provider})
	if got := FindSessionModel(registered, model.Provider, "missing"); got != nil {
		t.Fatalf("unknown model restored: %#v", got)
	}
	if got := FindSessionModel(registered, model.Provider, model.ID); !reflect.DeepEqual(got, &model) {
		t.Fatalf("restored model = %#v, want %#v", got, &model)
	}
}
