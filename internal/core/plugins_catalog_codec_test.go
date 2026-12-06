package core

import (
	"strings"
	"testing"
)

func TestPluginListingSchema(t *testing.T) {
	valid := `{"models":[{"id":"router","name":"Router","contextWindow":200000,"maxTokens":32000,"reasoning":true,"input":["text","image"]}],"errors":[{"plugin":"bad.py","message":"broken"}]}`
	var listing pluginListingWire
	if err := decodePluginListing([]byte(valid), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Models) != 1 || listing.Models[0].ID != "router" || len(listing.Errors) != 1 {
		t.Fatalf("unexpected listing: %+v", listing)
	}
	for _, invalid := range []string{
		strings.Replace(valid, `"reasoning":true,`, "", 1),
		strings.Replace(valid, `"contextWindow":200000`, `"contextWindow":null`, 1),
		strings.Replace(valid, `["text","image"]`, `["text",null]`, 1),
		strings.Replace(valid, `"message":"broken"`, `"Message":"broken"`, 1),
		strings.Replace(valid, `"models":[`, `"models":null,"ignored":[`, 1),
	} {
		if err := decodePluginListing([]byte(invalid), &listing); err == nil {
			t.Errorf("accepted invalid listing: %s", invalid)
		}
	}
}
