package config

import "testing"

func TestTLSRequiresCredentials(t *testing.T) {
	t.Setenv("GITFORM_TLS_CERT_FILE", "")
	t.Setenv("GITFORM_TLS_KEY_FILE", "")
	if _, err := TLSConfig(true); err == nil {
		t.Fatal("missing server credentials accepted")
	}
}
