package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kimata1007/gitform/internal/domain"
)

type tokenFunc func(context.Context) (string, error)

func (f tokenFunc) Token(ctx context.Context) (string, error) {
	return f(ctx)
}

func TestAppGitBoundary(t *testing.T) {
	ctx := context.Background()
	root := initGitRepo(t, false)
	target := t.TempDir()
	gitTestRun(t, target, "init", "--bare")
	sha := domain.CommitSHA(gitTestRun(t, root, "rev-parse", "HEAD"))
	gitTestRun(t, root, "remote", "add", "origin", "git@github.com:acme/demo")
	// This rewrite would apply after converting the SSH URL back to HTTPS if
	// the authenticated command still read the source repository config.
	gitTestRun(t, root, "config", "url.https://wrong.invalid/.insteadOf", "https://github.com/")
	gitTestRun(t, root, "config", "credential.helper", "!exit 97")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := fmt.Sprintf(`#!/bin/sh
set -eu
git=%q
target=%q
case "$1" in
	--config-env=*)
		test -z "${GIT_TRACE_CURL-}"
		test -z "${GIT_CONFIG_COUNT-}"
		test "$( "$git" "$1" "$2" "$3" config --get http.https://github.com/.extraHeader )" = 'Authorization: Basic eC1hY2Nlc3MtdG9rZW46dGVzdC10b2tlbg=='
		test "$( "$git" "$2" "$3" config --get http.followRedirects )" = false
		shift 7
		test "$2" = "--"
		test "$3" = "https://github.com/acme/demo.git"
		case "$*" in *test-token*|*eC1hY2Nlc3MtdG9rZW46*) exit 98 ;; esac
		if [ "$1" = push ]; then
			test -f "$GIT_DIR/objects/info/alternates"
		fi
		# Route the validated command to a real local bare Git fixture.
		exec "$git" "$1" -- "$target" "$4"
		;;
	*) exec "$git" "$@" ;;
esac
`, realGit, target)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Avoid setting GIT_TRACE_CURL for real local commands used by this test.
	t.Setenv("GIT_TRACE_CURL", "0")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	calls := 0
	adapter := Adapter{Tokens: tokenFunc(func(context.Context) (string, error) {
		calls++
		return "test-token", nil
	})}
	repo, err := adapter.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Push(ctx, "origin", "feature", sha); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, target, "rev-parse", "refs/heads/feature"); got != string(sha) {
		t.Fatalf("pushed %s, want %s", got, sha)
	}
	if calls != 2 {
		t.Fatalf("push and verification expected two token lookups, got %d", calls)
	}
	got, found, err := repo.RemoteSHA(ctx, "origin", "feature")
	if err != nil || !found || got != sha {
		t.Fatalf("RemoteSHA = %s, %t, %v", got, found, err)
	}
	gitTestRun(t, root, "config", "--add", "remote.origin.pushurl", "https://wrong.invalid/acme/demo")
	if _, _, err := repo.RemoteSHA(ctx, "origin", "feature"); err == nil {
		t.Fatal("accepted untrusted remote")
	}
	gitTestRun(t, root, "config", "--add", "remote.origin.pushurl", "git@github.com:acme/demo")
	if err := repo.Push(ctx, "origin", "feature", sha); err == nil {
		t.Fatal("accepted multiple push URLs")
	}
	if calls != 3 {
		t.Fatalf("queried token before validating remotes, got %d calls", calls)
	}
}

func TestAppGitFailureDoesNotExposeCommandOutputOrRetry(t *testing.T) {
	ctx := context.Background()
	root := initGitRepo(t, true)
	gitTestRun(t, root, "remote", "add", "origin", "https://github.com/acme/demo.git")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := fmt.Sprintf(`#!/bin/sh
case "$1" in
	--config-env=*) echo "$GITFORM_GIT_AUTH" >&2; echo test-token >&2; exit 12 ;;
	*) exec %q "$@" ;;
esac
`, realGit)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	repo, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	repo.tokens = tokenFunc(func(context.Context) (string, error) {
		return "", errors.New("token unavailable")
	})
	if _, _, err := repo.RemoteSHA(ctx, "origin", "feature"); err == nil || !strings.Contains(err.Error(), "token unavailable") {
		t.Fatalf("expected token failure, got %v", err)
	}
	calls := 0
	repo.tokens = tokenFunc(func(context.Context) (string, error) {
		calls++
		return "test-token", nil
	})
	err = repo.Push(ctx, "origin", "feature", "0123456789012345678901234567890123456789")
	if err == nil || strings.Contains(err.Error(), "test-token") || strings.Contains(err.Error(), "Authorization") {
		t.Fatalf("expected safe Git error, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("Git commands issued %d times, want 1", calls)
	}
}

func TestRemoteDefaultSHA(t *testing.T) {
	root := initGitRepo(t, false)
	target := t.TempDir()
	gitTestRun(t, target, "init", "--bare")
	gitTestRun(t, root, "remote", "add", "origin", target)
	repo := Repo{Root: root}
	if _, found, err := repo.RemoteDefaultSHA(t.Context(), "origin"); err != nil || found {
		t.Fatalf("empty remote HEAD: found=%t err=%v", found, err)
	}
	gitTestRun(t, root, "push", "origin", "HEAD:refs/heads/default")
	gitTestRun(t, target, "symbolic-ref", "HEAD", "refs/heads/default")
	want := domain.CommitSHA(gitTestRun(t, root, "rev-parse", "HEAD"))
	got, found, err := repo.RemoteDefaultSHA(t.Context(), "origin")
	if err != nil || !found || got != want {
		t.Fatalf("remote HEAD = %q, %t, %v; want %q", got, found, err, want)
	}
}
