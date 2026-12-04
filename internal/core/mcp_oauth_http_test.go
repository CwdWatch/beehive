package core

import "testing"

func TestOAuthResponseHeaderProjection(t *testing.T) {
	r := OAuthHttpResponse{Headers: [][2]string{{"content-type", "Application/JSON; charset=utf-8"}}}
	if h := r.Header("Content-Type"); h == nil || *h != "Application/JSON; charset=utf-8" {
		t.Fatalf("header=%v", h)
	}
	if c := r.ContentType(); c == nil || *c != "application/json" {
		t.Fatalf("content type=%v", c)
	}
	if r.Header("missing") != nil {
		t.Fatal("missing header unexpectedly present")
	}
}
