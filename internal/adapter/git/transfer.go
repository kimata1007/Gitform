package git

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/kimata1007/gitform/internal/adapter/githubremote"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

var sha1ObjectID = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ExportPack transfers reachable objects without consulting a remote or
// running repository hooks. The pack has no external delta dependencies.
func ExportPack(ctx context.Context, repo application.GitRepository, head domain.CommitSHA, limit int, bases ...domain.CommitSHA) ([]byte, error) {
	if !sha1ObjectID.MatchString(string(head)) {
		return nil, errors.New("expected a SHA-1 commit ID")
	}
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "-c", "protocol.allow=never", "pack-objects", "--stdout", "--revs")
	cmd.Dir = repo.RootPath()
	cmd.Env = append(remoteEnv(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	revisions := string(head) + "\n"
	for _, base := range bases {
		if !sha1ObjectID.MatchString(string(base)) {
			return nil, errors.New("invalid base commit")
		}
		// An unavailable base cannot be excluded. Send the full pack in that case.
		if _, err := run(ctx, repo.RootPath(), nil, nil, "cat-file", "-e", string(base)+"^{commit}"); err == nil {
			revisions += "^" + string(base) + "\n"
		}
	}
	cmd.Stdin = strings.NewReader(revisions)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	pack, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	if readErr != nil || len(pack) > limit {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if len(pack) > limit {
		return nil, errors.New("reachable Git objects exceed the controller transfer limit")
	}
	if err := errors.Join(readErr, waitErr); err != nil {
		return nil, fmt.Errorf("export Git objects: %w", err)
	}
	return pack, nil
}

type receivedRepo struct {
	Repo
	head domain.CommitSHA
}

func (r receivedRepo) ValidateBranch(ctx context.Context, branch domain.Branch) error {
	if strings.HasPrefix(string(branch), "-") {
		return errors.New("invalid branch name")
	}
	_, err := runIsolated(ctx, r.Root, remoteEnv(), "check-ref-format", "refs/heads/"+string(branch))
	return err
}

func (r receivedRepo) Ref(context.Context, domain.Branch) (domain.CommitSHA, bool, error) {
	return r.head, r.head != "", nil
}

// ReceivePack creates an isolated bare object store for a single request.
// There are no refs to update in the controller.
func ReceivePack(ctx context.Context, tokens TokenProvider, remote string, head domain.CommitSHA, pack []byte, bases ...domain.CommitSHA) (application.GitRepository, func() error, error) {
	if (head == "") != (len(pack) == 0) || (head != "" && !sha1ObjectID.MatchString(string(head))) {
		return nil, nil, errors.New("invalid object transfer")
	}
	dir, err := os.MkdirTemp("", "gitform-receive-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() error {
		return os.RemoveAll(dir)
	}
	env := remoteEnv()
	env = append(env, "GIT_DIR="+dir)
	setup := func() error {
		if _, err := runIsolated(ctx, dir, env, "init", "--bare", "--template=", "--object-format=sha1"); err != nil {
			return err
		}
		if _, err := runIsolated(ctx, dir, env, "remote", "add", "--", "origin", remote); err != nil {
			return err
		}
		for _, base := range bases {
			if !sha1ObjectID.MatchString(string(base)) || tokens == nil {
				return errors.New("invalid or unavailable Git base")
			}
			if err := fetchBase(ctx, dir, remote, base, tokens); err != nil {
				return err
			}
		}
		if head == "" {
			return nil
		}
		cmd := exec.CommandContext(ctx, "git", "index-pack", "--stdin", "--strict", "--max-input-size="+fmt.Sprint(len(pack)), "--threads=1")
		cmd.Dir = dir
		cmd.Env = env
		cmd.Stdin = bytes.NewReader(pack)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("verify received Git pack: %w", err)
		}
		kind, err := runIsolated(ctx, dir, env, "cat-file", "-t", string(head))
		if err != nil || strings.TrimSpace(string(kind)) != "commit" {
			return errors.New("declared head is absent from the pack or is not a commit")
		}
		return nil
	}
	if err := setup(); err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}
	return receivedRepo{Repo: Repo{Root: dir, CommonDir: dir, tokens: tokens}, head: head}, cleanup, nil
}

// fetchBase retrieves the negotiated parent from the authenticated GitHub
// remote. Git verifies object hashes and index-pack verifies the incoming pack.
func fetchBase(ctx context.Context, dir, remote string, base domain.CommitSHA, tokens TokenProvider) error {
	_, _, target, err := githubremote.Parse(remote)
	if err != nil {
		return err
	}
	token, err := tokens.Token(ctx)
	if err != nil || token == "" {
		return errors.New("cannot obtain GitHub installation token")
	}
	auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	env := append(remoteEnv(), "GIT_DIR="+dir, "GITFORM_GIT_AUTH=Authorization: Basic "+auth)
	_, err = runIsolated(ctx, dir, env, "--config-env=http.https://github.com/.extraHeader=GITFORM_GIT_AUTH",
		"-c", "http.followRedirects=false", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"fetch", "--no-tags", "--no-write-fetch-head", "--", target, string(base))
	if err != nil {
		return fmt.Errorf("fetch negotiated Git base: %w", err)
	}
	return nil
}
