package http

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/config"
)

func makeTestCA(t *testing.T, serial int64) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "test CA " + big.NewInt(serial).String()},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return template, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func makeTestIdentity(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, usage x509.ExtKeyUsage, serial int64) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

func TestControllerTLSAuthenticatesServerWithoutClientCertificate(t *testing.T) {
	ca, caKey, caPEM := makeTestCA(t, 1)
	cert, key := makeTestIdentity(t, ca, caKey, x509.ExtKeyUsageServerAuth, 2)
	dir := t.TempDir()
	for _, item := range []struct {
		env  string
		name string
		pem  []byte
	}{
		{"GITFORM_CONTROLLER_TLS_CERT_FILE", "cert.pem", cert},
		{"GITFORM_CONTROLLER_TLS_KEY_FILE", "key.pem", key},
		{"GITFORM_CONTROLLER_CLIENT_TLS_CA_FILE", "ca.pem", caPEM},
	} {
		path := filepath.Join(dir, item.name)
		if err := os.WriteFile(path, item.pem, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(item.env, path)
	}
	serverTLS, err := config.ControllerTLSConfig(true)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS, err := config.ControllerTLSConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS.ServerName = "127.0.0.1"
	clientConn, serverConn := net.Pipe()
	defer func() { _ = clientConn.Close() }()
	defer func() { _ = serverConn.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server := tls.Server(serverConn, serverTLS)
	done := make(chan error, 1)
	go func() {
		done <- server.HandshakeContext(ctx)
	}()
	client := tls.Client(clientConn, clientTLS)
	if err := client.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if client.ConnectionState().Version != tls.VersionTLS13 || len(client.ConnectionState().VerifiedChains) == 0 {
		t.Fatal("expected validated TLS 1.3 server identity")
	}
	if len(server.ConnectionState().PeerCertificates) != 0 {
		t.Fatal("controller connection unexpectedly used a client certificate")
	}
}
