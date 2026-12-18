package config

import (
	"strings"
	"testing"
)

func TestGitHubAppConfig(t *testing.T) {
	const (
		app          = "GITFORM_GITHUB_APP_ID"
		installation = "GITFORM_GITHUB_APP_INSTALLATION_ID"
		key          = "GITFORM_GITHUB_APP_PRIVATE_KEY_FILE"
	)
	for _, tc := range []struct{ appID, installationID, file, badKey string }{
		{"23", "45", "/keys/app.pem", ""},
		{"-23", "45", "/keys/app.pem", app},
		{"23", "invalid", "/keys/app.pem", installation},
		{"23", "0", "/keys/app.pem", installation},
		{"23", "45", "", key},
	} {
		t.Run(tc.badKey, func(t *testing.T) {
			t.Setenv(app, tc.appID)
			t.Setenv(installation, tc.installationID)
			t.Setenv(key, tc.file)
			got, err := GitHubApp()
			if tc.badKey != "" {
				if err == nil || !strings.Contains(err.Error(), tc.badKey) {
					t.Fatalf("expected configuration error for %s, got %v", tc.badKey, err)
				}
			} else if err != nil || got != (GitHubAppConfig{23, 45, "/keys/app.pem"}) {
				t.Fatalf("unexpected GitHub App config: %+v, %v", got, err)
			}
		})
	}
}
