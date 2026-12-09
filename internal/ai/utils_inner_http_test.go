package ai

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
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

	response, err := Send(NewRequestOptions(http.MethodGet, server.URL))
	if err != nil {
		t.Fatal(err)
	}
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
	response, err := Send(NewRequestOptions(http.MethodGet, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Close()
	got, err := response.ReadAllText()
	if err != nil {
		t.Fatal(err)
	}
	if got != "cut \uFFFD" {
		t.Fatalf("body = %q, want %q", got, "cut \uFFFD")
	}
}

func TestSendAddsJSONContentTypeOnlyWhenMissing(t *testing.T) {
	seen := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Content-Type")
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	body := "{}"
	first := NewRequestOptions(http.MethodPost, server.URL)
	first.Body = &body
	response, err := Send(first)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Close()
	second := NewRequestOptions(http.MethodPost, server.URL)
	second.Body = &body
	second.Headers = [][2]string{{"cOnTeNt-TyPe", "text/plain"}}
	response, err = Send(second)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Close()
	if got := <-seen; got != "application/json" {
		t.Fatalf("default content type = %q", got)
	}
	if got := <-seen; got != "text/plain" {
		t.Fatalf("caller content type = %q", got)
	}
}

func TestProviderHTTPTransportsOfferExpectedALPN(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	offered := make(chan []string, 2)
	go func() {
		for range 2 {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			server := tls.Server(conn, &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				offered <- append([]string(nil), hello.SupportedProtos...)
				return nil, errors.New("capture ALPN only")
			}})
			_ = server.Handshake()
			_ = server.Close()
		}
	}()

	url := "https://" + listener.Addr().String() + "/"
	for _, test := range []struct {
		transport HTTPTransport
		want      []string
	}{
		{HTTPTransport1, []string{"http/1.1"}},
		{HTTPTransportH2ALPN, []string{"h2", "http/1.1"}},
	} {
		request := NewRequestOptions(http.MethodGet, url)
		request.Transport = test.transport
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		request.Context = ctx
		_, _ = Send(request)
		cancel()
		select {
		case got := <-offered:
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("ALPN protocols = %v, want %v", got, test.want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("server did not receive ClientHello")
		}
	}
}

func TestSendCancellationAndTimeoutErrors(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	request := NewRequestOptions(http.MethodGet, "http://127.0.0.1:1")
	request.Context = canceled
	_, err := Send(request)
	var providerError *ProviderError
	if !errors.As(err, &providerError) || providerError.Kind != "aborted" {
		t.Fatalf("canceled request error = %#v", err)
	}

	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	timeout := uint64(50)
	request = NewRequestOptions(http.MethodGet, server.URL)
	request.TimeoutMS = &timeout
	_, err = Send(request)
	<-started
	if !errors.As(err, &providerError) || providerError.Kind != "connection" || providerError.Connection.Kind.Kind != "timeout" {
		t.Fatalf("timed out request error = %#v", err)
	}
	if providerError.Connection.Profile.Kind != "sdk" {
		t.Fatalf("timeout profile = %q", providerError.Connection.Profile.Kind)
	}
}
