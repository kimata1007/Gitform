package controllerauth

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIssueRegistersOneAPIKeyPerAgent(t *testing.T) {
	policy := PolicyFile(filepath.Join(t.TempDir(), "controller", "agents.json"))
	keys := make(map[string]struct{})
	for _, name := range []string{"first.token", "second.token"} {
		output := filepath.Join(filepath.Dir(string(policy)), name)
		expires, err := policy.Issue(output)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(output)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("token mode = %o", info.Mode().Perm())
		}
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		token := strings.TrimSpace(string(data))
		if _, exists := keys[token]; exists {
			t.Fatal("issued the same token twice")
		}
		keys[token] = struct{}{}
		record, err := policy.Authenticate(token)
		if err != nil {
			t.Fatal(err)
		}
		if !record.ExpiresAt.Equal(expires) || record.Repositories != nil {
			t.Fatal("issued token has incorrect expiration or unexpected repository restrictions")
		}
		for _, remote := range []string{"https://github.com/example/first", "https://github.com/example/second"} {
			if !record.Allows(remote) {
				t.Errorf("agent token rejected a valid repository: %s", remote)
			}
		}
	}
	data, err := os.ReadFile(string(policy))
	if err != nil {
		t.Fatal(err)
	}
	for token := range keys {
		if _, err := policy.Authenticate(token); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(token)) {
			t.Fatal("controller policy contains a plaintext token")
		}
	}
}

func TestIssuePreservesExistingScopedKey(t *testing.T) {
	policy := PolicyFile(filepath.Join(t.TempDir(), "agents.json"))
	token := strings.Repeat("a", 64)
	data := []byte(`[{"sha256":"` + digestToken(token) + `","expires_at":"2099-01-01T00:00:00Z","repositories":["owner/one"]}]`)
	if err := os.WriteFile(string(policy), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Issue(filepath.Join(filepath.Dir(string(policy)), "agent.token")); err != nil {
		t.Fatal(err)
	}
	record, err := policy.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	if !record.Allows("https://github.com/owner/one") || record.Allows("https://github.com/owner/two") {
		t.Fatal("existing repository restrictions changed")
	}
}

func TestIssuePreservesMalformedPolicy(t *testing.T) {
	dir := t.TempDir()
	policy := PolicyFile(filepath.Join(dir, "agents.json"))
	if err := os.WriteFile(string(policy), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Issue(filepath.Join(filepath.Dir(string(policy)), "agent.token")); err == nil {
		t.Fatal("issuance accepted a malformed policy")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("unexpected files after failure: %v", entries)
	}
	data, err := os.ReadFile(string(policy))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "broken" {
		t.Fatal("issuance changed the malformed policy")
	}
}

func TestIssueDoesNotOverwriteLocalToken(t *testing.T) {
	dir := t.TempDir()
	policy := PolicyFile(filepath.Join(dir, "agents.json"))
	output := filepath.Join(dir, "controller.token")
	if _, err := policy.Issue(output); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Issue(output); err == nil {
		t.Fatal("issuance replaced an existing local token")
	}
	after, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	records, err := policy.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || len(records) != 1 {
		t.Fatal("repeated issuance changed the existing credential")
	}
}
