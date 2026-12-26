package controllerauth

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIssueRegistersScopedAPIKey(t *testing.T) {
	dir := t.TempDir()
	policy := PolicyFile(filepath.Join(dir, "agents.json"))
	var keys []string
	for _, repo := range []string{"Example/First", "example/second"} {
		output := filepath.Join(dir, filepath.Base(repo)+".token")
		expires, err := policy.Issue(output, []string{repo}, time.Hour)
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
		keys = append(keys, token)
		record, err := policy.Authenticate(token)
		if err != nil {
			t.Fatal(err)
		}
		if !record.ExpiresAt.Equal(expires) || !record.Allows("https://github.com/"+repo) || record.Allows("https://github.com/example/unlisted") {
			t.Fatal("issued token has incorrect scope or expiration")
		}
	}
	if keys[0] == keys[1] {
		t.Fatal("issued the same token twice")
	}
	for _, token := range keys {
		if _, err := policy.Authenticate(token); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(string(policy))
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range keys {
		if bytes.Contains(data, []byte(token)) {
			t.Fatal("controller policy contains a plaintext token")
		}
	}
}

func TestIssuePreservesFilesOnFailure(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "agents.json")
	output := filepath.Join(dir, "agent.token")
	policy := PolicyFile(policyPath)
	if err := os.WriteFile(policyPath, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Issue(output, []string{"owner/repo"}, time.Hour); err == nil {
		t.Fatal("issuance overwrote an existing output")
	}
	for path, want := range map[string]string{policyPath: "[]", output: "existing"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != want {
			t.Fatalf("changed %s after failed issuance", path)
		}
	}
	if _, err := policy.Issue(output+".new", []string{"/local/path"}, time.Hour); err == nil {
		t.Fatal("issuance accepted a local path")
	}
	if _, err := policy.Issue(output+".new", []string{"owner/repo"}, 0); err == nil {
		t.Fatal("issuance accepted a zero TTL")
	}
	if _, err := policy.Issue(policyPath, []string{"owner/repo"}, time.Hour); err == nil {
		t.Fatal("issuance accepted its own policy as the output")
	}
	if err := os.WriteFile(policyPath, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.Issue(output+".new", []string{"owner/repo"}, time.Hour); err == nil {
		t.Fatal("issuance accepted a malformed policy")
	}
	if _, err := os.Stat(output + ".new"); !os.IsNotExist(err) {
		t.Fatalf("unexpected output after failure: %v", err)
	}
}
