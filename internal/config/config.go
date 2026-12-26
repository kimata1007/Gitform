package config

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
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

// ControllerAuthFile returns the controller's policy path.
func ControllerAuthFile() (string, error) {
	return userConfigFile("GITFORM_CONTROLLER_AUTH_FILE", "controller", "agents.json")
}

// ControllerTokenFile returns the local agent's credential path.
func ControllerTokenFile() (string, error) {
	return userConfigFile("GITFORM_CONTROLLER_TOKEN_FILE", "controller.token")
}

func userConfigFile(environment string, elements ...string) (string, error) {
	if path := os.Getenv(environment); path != "" {
		return path, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{base, "gitform"}, elements...)...), nil
}

func IsLoopback(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func LocalAgentToken(create bool) (string, error) {
	lock, _, err := Paths()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(lock)
	path := filepath.Join(dir, "agent.token")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && create {
		if err := createLocalToken(dir, path); err != nil {
			return "", err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() != 64 {
		return "", errors.New("invalid local agent token file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := string(data)
	if !ValidControllerToken(token) {
		return "", errors.New("invalid local agent token")
	}
	return token, nil
}

func createLocalToken(dir, path string) error {
	file, err := os.CreateTemp(dir, ".agent-token-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		_ = file.Close()
		return err
	}
	_, writeErr := file.WriteString(hex.EncodeToString(random[:]))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := os.Link(file.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func BearerToken(values []string) string {
	if len(values) != 1 {
		return ""
	}
	scheme, token, _ := strings.Cut(values[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || !ValidControllerToken(token) {
		return ""
	}
	return token
}

func ControllerTLSConfig(server bool) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS13}
	if server {
		cert, err := tls.LoadX509KeyPair(os.Getenv("GITFORM_CONTROLLER_TLS_CERT_FILE"), os.Getenv("GITFORM_CONTROLLER_TLS_KEY_FILE"))
		if err != nil {
			return nil, fmt.Errorf("load controller TLS identity: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	} else if path := os.Getenv("GITFORM_CONTROLLER_CLIENT_TLS_CA_FILE"); path != "" {
		pool, err := loadCA(path)
		if err != nil {
			return nil, err
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

func loadCA(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("load TLS CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("invalid TLS CA")
	}
	return pool, nil
}

// ValidControllerToken accepts a 256-bit token encoded as hexadecimal.
func ValidControllerToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}
