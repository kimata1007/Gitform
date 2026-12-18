package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kimata1007/gitform/internal/adapter/githubremote"
)

type TokenProvider interface {
	Token(context.Context) (string, error)
}

func (r Repo) runRemote(ctx context.Context, remote, operation, uncredentialedTarget, ref string) ([]byte, error) {
	if r.tokens == nil {
		return run(ctx, r.Root, nil, nil, operation, "--", uncredentialedTarget, ref)
	}
	_, _, target, err := githubremote.Parse(remote)
	if err != nil {
		return nil, err
	}
	// Use a disposable repository to exclude local Git configuration, hooks and
	// includes. Git would otherwise apply URL rewrites again to the explicit URL.
	dir, err := os.MkdirTemp("", "gitform-remote-")
	if err != nil {
		return nil, fmt.Errorf("create isolated Git directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	env := remoteEnv()
	if operation == "push" {
		env, err = r.pushEnv(ctx, dir, env)
		if err != nil {
			return nil, err
		}
	}
	token, err := r.tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("git %s: obtain GitHub App token: %w", operation, err)
	}
	if token == "" {
		return nil, errors.New("GitHub App returned an empty installation token")
	}
	auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	env = append(env, "GITFORM_GIT_AUTH=Authorization: Basic "+auth)
	options := []string{
		"--config-env=http.https://github.com/.extraHeader=GITFORM_GIT_AUTH",
		"-c", "http.followRedirects=false",
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
	}
	out, err := runIsolated(ctx, dir, env, append(options, operation, "--", target, ref)...)
	if err != nil {
		return nil, fmt.Errorf("git %s to github.com failed: %w", operation, err)
	}
	return out, nil
}

func (r Repo) pushEnv(ctx context.Context, dir string, env []string) ([]string, error) {
	format, err := run(ctx, r.Root, nil, nil, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, errors.New("cannot determine Git object format for push")
	}
	if _, err := runIsolated(ctx, dir, env, "init", "--bare", "--template=", "--object-format="+strings.TrimSpace(string(format))); err != nil {
		return nil, fmt.Errorf("initialize isolated Git directory: %w", err)
	}
	// Reuse the source object database and shallow boundary for pack generation.
	// All repository configuration comes from the temporary bare repository.
	shallow := filepath.Join(r.CommonDir, "shallow")
	if b, err := os.ReadFile(shallow); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "shallow"), b, 0o600); err != nil {
			return nil, fmt.Errorf("copy Git shallow boundary: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read Git shallow boundary: %w", err)
	}
	objects := filepath.Join(r.CommonDir, "objects")
	if strings.ContainsAny(objects, "\r\n") {
		return nil, errors.New("Git object directory path contains a newline")
	}
	if err := os.WriteFile(filepath.Join(dir, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("configure isolated Git object database: %w", err)
	}
	return append(env, "GIT_DIR="+dir), nil
}

func remoteEnv() []string {
	env := []string{
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_CEILING_DIRECTORIES=" + filepath.Clean(os.TempDir()),
	}
	// Allow only the environment needed to find Git and its system trust store.
	// In particular, Git configuration, helpers and tracing cannot be inherited.
	for _, name := range []string{"PATH", "SYSTEMROOT", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func runIsolated(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// Git/server output is untrusted and may echo the authorization header.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("Git exited with status %d", exit.ExitCode())
		}
		return nil, errors.New("could not run Git")
	}
	return stdout.Bytes(), nil
}
