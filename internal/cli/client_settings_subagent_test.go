package cli

import "testing"

func TestModelChoicesExposeInheritedAndOverridePolicy(t *testing.T) {
	choices := ModelChoices([]ModelCatalogItem{{Provider: "p", ID: "a", Name: "A"}, {Provider: "q", ID: "b", Name: "B"}}, []string{"p/*"}, []string{"q/b"}, false)
	if len(choices) != 2 || choices[0].Selector != "p/a" || !choices[0].Inherited || choices[0].Allowed || !choices[1].Allowed || choices[1].Inherited {
		t.Fatalf("choices: %#v", choices)
	}
}
