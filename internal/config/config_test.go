package config

import "testing"

func TestControllerTLSRequiresServerCredentials(t *testing.T) {
	t.Setenv("GITFORM_CONTROLLER_TLS_CERT_FILE", "")
	t.Setenv("GITFORM_CONTROLLER_TLS_KEY_FILE", "")
	if _, err := ControllerTLSConfig(true); err == nil {
		t.Fatal("missing server credentials accepted")
	}
}
