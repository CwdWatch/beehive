package ai

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"log"
	"net/http"
	"os"
	"sync"
)

var rootPoolOnce sync.Once
var sharedRootPool *x509.CertPool
var httpTransportOnce sync.Once
var sharedHTTPTransport *http.Transport

func sharedRoots() *x509.CertPool {
	rootPoolOnce.Do(func() {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if path, ok := os.LookupEnv("NODE_EXTRA_CA_CERTS"); ok {
			loadExtraCACertificates(pool, path)
		}
		sharedRootPool = pool
	})
	return sharedRootPool
}
func loadExtraCACertificates(pool *x509.CertPool, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Printf("NODE_EXTRA_CA_CERTS could not be loaded from %q: %v", path, err)
		return
	}
	loaded := 0
	for len(data) > 0 {
		block, rest := pem.Decode(data)
		if block == nil {
			log.Printf("NODE_EXTRA_CA_CERTS could not be fully loaded from %q: invalid PEM; keeping certificates loaded before the error", path)
			break
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			log.Printf("NODE_EXTRA_CA_CERTS could not be fully loaded from %q: %v; keeping certificates loaded before the error", path, err)
			break
		}
		pool.AddCert(certificate)
		loaded++
	}
	if loaded == 0 {
		log.Printf("NODE_EXTRA_CA_CERTS could not be fully loaded from %q: empty CA bundle", path)
	}
}

func tlsConfig(alpn []string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: sharedRoots(), NextProtos: append([]string(nil), alpn...)}
}

// NewHTTPClient returns an HTTP client using the process-wide TLS trust configuration.
func NewHTTPClient() *http.Client {
	httpTransportOnce.Do(func() {
		sharedHTTPTransport = &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: tlsConfig([]string{"h2", "http/1.1"}), ForceAttemptHTTP2: true}
	})
	return &http.Client{Transport: sharedHTTPTransport}
}

// WebSocketTLSConfig returns the shared trust configuration without ALPN negotiation.
func WebSocketTLSConfig() *tls.Config { return tlsConfig(nil) }
