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
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/config"
)

func TestControllerMutualTLSUsesSeparateClientCA(t *testing.T) {
	ca, key, certPEM := makeTestCA(t, 1)
	wrongCA, wrongKey, _ := makeTestCA(t, 2)
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	configureIdentity := func(prefix string, cert, key []byte) {
		t.Helper()
		certFile := filepath.Join(dir, prefix+"cert.pem")
		keyFile := filepath.Join(dir, prefix+"key.pem")
		if err := os.WriteFile(certFile, cert, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyFile, key, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(prefix+"CERT_FILE", certFile)
		t.Setenv(prefix+"KEY_FILE", keyFile)
	}
	serverCert, serverKey := makeTestIdentity(t, ca, key, x509.ExtKeyUsageServerAuth, 3)
	configureIdentity("GITFORM_CONTROLLER_TLS_", serverCert, serverKey)
	t.Setenv("GITFORM_CONTROLLER_TLS_CLIENT_CA_FILE", caFile)
	serverTLS, err := config.ControllerTLSConfig(true)
	if err != nil {
		t.Fatal(err)
	}

	agentCert, agentKey := makeTestIdentity(t, ca, key, x509.ExtKeyUsageClientAuth, 4)
	configureIdentity("GITFORM_CONTROLLER_CLIENT_TLS_", agentCert, agentKey)
	t.Setenv("GITFORM_CONTROLLER_CLIENT_TLS_CA_FILE", caFile)
	agentTLS, err := config.ControllerTLSConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	cliCert, cliKey := makeTestIdentity(t, wrongCA, wrongKey, x509.ExtKeyUsageClientAuth, 5)
	cliPair, err := tls.X509KeyPair(cliCert, cliKey)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		cert []tls.Certificate
		want bool
	}{
		{"trusted agent", agentTLS.Certificates, true},
		{"missing certificate", nil, false},
		{"CLI certificate from another CA", []tls.Certificate{cliPair}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := agentTLS.Clone()
			cfg.Certificates = nil
			if len(tc.cert) != 0 {
				cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
					return &tc.cert[0], nil
				}
			}
			clientConn, serverConn := net.Pipe()
			defer func() { _ = clientConn.Close() }()
			defer func() { _ = serverConn.Close() }()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			cfg.ServerName = "127.0.0.1"
			server := tls.Server(serverConn, serverTLS)
			client := tls.Client(clientConn, cfg)
			serverDone := make(chan error, 1)
			go func() {
				defer func() { _ = serverConn.Close() }()
				serverDone <- server.HandshakeContext(ctx)
			}()
			clientErr := client.HandshakeContext(ctx)
			if !tc.want && clientErr == nil {
				deadline, _ := ctx.Deadline()
				if err := clientConn.SetReadDeadline(deadline); err != nil {
					t.Fatal(err)
				}
				var alert [1]byte
				_, clientErr = client.Read(alert[:])
			}
			// The TLS 1.3 client can finish sending its handshake before the
			// server rejects the client identity.
			serverErr := <-serverDone
			if tc.want {
				if clientErr != nil || serverErr != nil || server.ConnectionState().Version != tls.VersionTLS13 {
					t.Fatalf("expected TLS 1.3: client=%v server=%v", clientErr, serverErr)
				}
			} else if serverErr == nil || errors.Is(serverErr, context.DeadlineExceeded) {
				t.Fatalf("server did not reject the untrusted identity: client=%v server=%v", clientErr, serverErr)
			}
		})
	}
}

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
