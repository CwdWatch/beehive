package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProviderHeaderTimeoutDoesNotLimitResponseBody(t *testing.T) {
	previous := providerHeaderTimeout
	providerHeaderTimeout = 50 * time.Millisecond
	defer func() { providerHeaderTimeout = previous }()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-release
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	request, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := doProviderRequest(request)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	defer response.Body.Close()
	// The body must remain readable after the header timeout has passed.
	<-time.After(2 * providerHeaderTimeout)
	close(release)
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "ok" {
		t.Fatalf("body = %q, %v", body, err)
	}
}

func TestHttpResponseNextTextRejoinsSplitUTF8(t *testing.T) {
	firstWritten := make(chan struct{})
	releaseSecond := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("hi \xE4"))
		w.(http.Flusher).Flush()
		close(firstWritten)
		<-releaseSecond
		_, _ = w.Write([]byte("\xBD\xA0!"))
	}))
	defer server.Close()

	raw, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response := &HttpResponse{body: raw.Body, ctx: context.Background(), readTimeout: providerReadTimeout}
	defer response.Close()
	<-firstWritten
	first, ok, err := response.NextText()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || first != "hi " {
		t.Fatalf("first chunk = %q, %v; want \"hi \", true", first, ok)
	}
	close(releaseSecond)
	var got strings.Builder
	got.WriteString(first)
	for {
		chunk, ok, err := response.NextText()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		got.WriteString(chunk)
	}
	if got.String() != "hi 你!" {
		t.Fatalf("body = %q, want %q", got.String(), "hi 你!")
	}
}

func TestHttpResponseReadAllTextReplacesTornUTF8AtEOF(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("cut \xE4\xBD"))
	}))
	defer server.Close()
	raw, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response := &HttpResponse{body: raw.Body, ctx: context.Background(), readTimeout: providerReadTimeout}
	defer response.Close()
	got, err := response.ReadAllText()
	if err != nil {
		t.Fatal(err)
	}
	if got != "cut \uFFFD" {
		t.Fatalf("body = %q, want %q", got, "cut \uFFFD")
	}
}
