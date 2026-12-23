package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func Env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func Paths() (string, string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(base, "gitform")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", "", err
	}
	return filepath.Join(dir, "agent.lock"), filepath.Join(dir, "agent.pid"), nil
}

func TLSConfig(server bool) (*tls.Config, error) {
	return tlsConfig("GITFORM_", server)
}

func ControllerTLSConfig(server bool) (*tls.Config, error) {
	return tlsConfig("GITFORM_CONTROLLER_", server)
}

func tlsConfig(role string, server bool) (*tls.Config, error) {
	prefix := role + "CLIENT_TLS_"
	caKey := prefix + "CA_FILE"
	if server {
		prefix = role + "TLS_"
		caKey = prefix + "CLIENT_CA_FILE"
	}
	cert, err := tls.LoadX509KeyPair(os.Getenv(prefix+"CERT_FILE"), os.Getenv(prefix+"KEY_FILE"))
	if err != nil {
		return nil, fmt.Errorf("load TLS identity: %w", err)
	}
	pem, err := os.ReadFile(os.Getenv(caKey))
	if err != nil {
		return nil, fmt.Errorf("load TLS CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("invalid TLS CA")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if server {
		config.ClientAuth = tls.RequireAndVerifyClientCert
		config.ClientCAs = pool
	} else {
		config.RootCAs = pool
	}
	return config, nil
}
