package ai

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadExtraCACertificatesKeepsValidPrefix(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test root"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "extra.pem")
	payload := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), []byte("-----BEGIN CERTIFICATE-----\ninvalid\n-----END CERTIFICATE-----\n")...)
	if err := os.WriteFile(file, payload, 0600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	loadExtraCACertificates(pool, file)
	subjects := pool.Subjects()
	if len(subjects) != 1 || !bytes.Equal(subjects[0], certificate.RawSubject) {
		t.Fatalf("valid certificate prefix not retained: %d subjects", len(subjects))
	}
}

func TestNewHTTPClientAndWebSocketTLSConfigShareTrustRoots(t *testing.T) {
	client := NewHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok || !transport.ForceAttemptHTTP2 {
		t.Fatal("HTTP client does not offer HTTP/2")
	}
	if transport.TLSClientConfig.RootCAs == nil || len(transport.TLSClientConfig.NextProtos) != 2 {
		t.Fatal("HTTP TLS configuration is incomplete")
	}
	config := WebSocketTLSConfig()
	if config.RootCAs != transport.TLSClientConfig.RootCAs || len(config.NextProtos) != 0 {
		t.Fatal("WebSocket TLS configuration did not reuse roots without ALPN")
	}
}
