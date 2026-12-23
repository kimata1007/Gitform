package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kimata1007/gitform/internal/adapter/githubremote"
	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

var (
	ErrRefNotFound = errors.New("git ref not found")
	ErrRefConflict = errors.New("git ref changed concurrently")
)

type CommandError struct {
	ExitCode int
	Stderr   string
	Cause    error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("git command failed (exit %d): %s", e.ExitCode, e.Stderr)
}

func (e *CommandError) Unwrap() error {
	return e.Cause
}

type Repo struct {
	Root            string
	CommonDir       string
	tokens          TokenProvider
	canonicalRemote bool
}

type Draft struct {
	SHA         domain.CommitSHA
	Tree        domain.TreeSHA
	Parent      domain.CommitSHA
	ExpectedOld domain.CommitSHA
	HadOldRef   bool
}

func Open(ctx context.Context, path string) (Repo, error) {
	rootBytes, err := run(ctx, path, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return Repo{}, err
	}
	root := string(bytes.TrimSpace(rootBytes))
	commonBytes, err := run(ctx, root, nil, nil, "rev-parse", "--git-common-dir")
	if err != nil {
		return Repo{}, err
	}
	common := string(bytes.TrimSpace(commonBytes))
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, common)
	}
	return Repo{Root: root, CommonDir: filepath.Clean(common)}, nil
}

type Adapter struct {
	Tokens          TokenProvider
	CanonicalRemote bool
}

func (a Adapter) Open(ctx context.Context, path string) (application.GitRepository, error) {
	r, err := Open(ctx, path)
	if err != nil {
		return nil, err
	}
	r.tokens = a.Tokens
	r.canonicalRemote = a.CanonicalRemote
	return r, nil
}

func (r Repo) RootPath() string {
	return r.Root
}

func (r Repo) CommonDirPath() string {
	return r.CommonDir
}

func (r Repo) RemoteURL(ctx context.Context, remote string) (string, error) {
	url, err := r.pushURL(ctx, remote)
	if err != nil || !r.canonicalRemote {
		return url, err
	}
	_, _, canonical, err := githubremote.Parse(url)
	return canonical, err
}

func (r Repo) ExcludePath(ctx context.Context) (string, error) {
	b, err := run(ctx, r.Root, nil, nil, "rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	return p, nil
}

func (r Repo) IndexTracksPlanDirectory(ctx context.Context) (bool, error) {
	b, err := run(ctx, r.Root, nil, nil, "ls-files", "--", ".gitform")
	return strings.TrimSpace(string(b)) != "", err
}

func (r Repo) PlanDirectoryTracked(ctx context.Context, branch domain.Branch) (bool, error) {
	ref, ok, err := r.Ref(ctx, branch)
	if err != nil {
		return false, err
	}
	base := "HEAD"
	if ok {
		base = "refs/heads/" + string(branch)
	} else if _, err = run(ctx, r.Root, nil, nil, "rev-parse", "--verify", "HEAD"); err != nil {
		return false, nil
	}
	_ = ref
	b, err := run(ctx, r.Root, nil, nil, "ls-tree", "-r", "--name-only", base, "--", ".gitform")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) != "", nil
}

func run(ctx context.Context, dir string, env []string, input []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	cmd.Env = append(cmd.Env, env...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		exitCode := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		}
		return nil, &CommandError{ExitCode: exitCode, Stderr: redact(strings.TrimSpace(stderr.String())), Cause: err}
	}
	return stdout.Bytes(), nil
}

func redact(s string) string {
	fields := strings.Fields(s)
	for i, v := range fields {
		if strings.Contains(v, "://") {
			if u, e := url.Parse(v); e == nil && u.User != nil {
				u.User = url.User("REDACTED")
				fields[i] = u.String()
			}
		}
	}
	return strings.Join(fields, " ")
}

func (r Repo) Command(ctx context.Context, args ...string) ([]byte, error) {
	return run(ctx, r.Root, nil, nil, args...)
}

func (r Repo) ValidateBranch(ctx context.Context, branch domain.Branch) error {
	_, err := run(ctx, r.Root, nil, nil, "check-ref-format", "--branch", string(branch))
	return err
}

func (r Repo) Ref(ctx context.Context, branch domain.Branch) (domain.CommitSHA, bool, error) {
	fullRef := "refs/heads/" + string(branch)
	b, err := run(ctx, r.Root, nil, nil, "for-each-ref", "--format=%(refname)%00%(objectname)", "--", fullRef)
	if err != nil {
		return "", false, err
	}
	fields := strings.SplitN(strings.TrimSpace(string(b)), "\x00", 2)
	if len(fields) != 2 || fields[0] != fullRef {
		return "", false, nil
	}
	return domain.CommitSHA(fields[1]), true, nil
}

func (r Repo) CommitObject(ctx context.Context, sha domain.CommitSHA) (domain.DraftCommit, error) {
	if !validObjectID(string(sha)) {
		return domain.DraftCommit{}, fmt.Errorf("invalid commit object ID")
	}
	b, err := run(ctx, r.Root, nil, nil, "show", "-s", "--format=%T%x00%P", string(sha))
	if err != nil {
		return domain.DraftCommit{}, err
	}
	fields := strings.SplitN(strings.TrimSpace(string(b)), "\x00", 2)
	if len(fields) != 2 || len(fields[0]) == 0 {
		return domain.DraftCommit{}, fmt.Errorf("invalid commit object response")
	}
	object := domain.DraftCommit{SHA: sha, Tree: domain.TreeSHA(fields[0])}
	if fields[1] != "" {
		object.Parent = domain.CommitSHA(strings.Fields(fields[1])[0])
	}
	return object, nil
}

func validObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, c := range value {
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' {
			continue
		}
		return false
	}
	return true
}

func (r Repo) CheckedOut(ctx context.Context, branch domain.Branch) (bool, error) {
	b, err := run(ctx, r.Root, nil, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return false, err
	}
	target := "branch refs/heads/" + string(branch)
	for _, line := range strings.Split(string(b), "\n") {
		if line == target {
			return true, nil
		}
	}
	return false, nil
}

func (r Repo) IsAncestor(ctx context.Context, ancestor, descendant domain.CommitSHA) (bool, error) {
	_, err := run(ctx, r.Root, nil, nil, "merge-base", "--is-ancestor", string(ancestor), string(descendant))
	if err == nil {
		return true, nil
	}
	var ce *CommandError
	if errors.As(err, &ce) && ce.ExitCode == 1 {
		return false, nil
	}
	return false, err
}

func (r Repo) pushURL(ctx context.Context, remote string) (string, error) {
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\r\n\x00") {
		return "", errors.New("invalid remote name")
	}
	urls, err := run(ctx, r.Root, nil, nil, "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		return "", fmt.Errorf("remote %q is not configured", remote)
	}
	all := strings.Split(strings.TrimSuffix(string(urls), "\n"), "\n")
	if len(all) != 1 || all[0] == "" {
		return "", fmt.Errorf("remote %q must have exactly one push URL", remote)
	}
	return all[0], nil
}

func (r Repo) RemoteSHA(ctx context.Context, remote string, branch domain.Branch) (domain.CommitSHA, bool, error) {
	url, err := r.pushURL(ctx, remote)
	if err != nil {
		return "", false, err
	}
	return r.remoteSHA(ctx, url, branch)
}

// RemoteDefaultSHA resolves the remote's HEAD without updating local refs.
func (r Repo) RemoteDefaultSHA(ctx context.Context, remote string) (domain.CommitSHA, bool, error) {
	url, err := r.pushURL(ctx, remote)
	if err != nil {
		return "", false, err
	}
	out, err := r.runRemote(ctx, url, "ls-remote", url, "HEAD")
	if err != nil {
		return "", false, err
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "", false, nil
	}
	if len(fields) != 2 || fields[1] != "HEAD" || !sha1ObjectID.MatchString(fields[0]) {
		return "", false, errors.New("invalid remote HEAD")
	}
	return domain.CommitSHA(fields[0]), true, nil
}

func (r Repo) remoteSHA(ctx context.Context, url string, branch domain.Branch) (domain.CommitSHA, bool, error) {
	b, err := r.runRemote(ctx, url, "ls-remote", url, "refs/heads/"+string(branch))
	if err != nil {
		return "", false, err
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return "", false, nil
	}
	return domain.CommitSHA(fields[0]), true, nil
}

func (r Repo) Push(ctx context.Context, remote string, branch domain.Branch, sha domain.CommitSHA) error {
	url, err := r.pushURL(ctx, remote)
	if err != nil {
		return err
	}
	_, err = r.runRemote(ctx, url, "push", remote, string(sha)+":refs/heads/"+string(branch))
	if err != nil {
		return err
	}
	actual, found, err := r.remoteSHA(ctx, url, branch)
	if err != nil {
		return err
	}
	if !found || actual != sha {
		return fmt.Errorf("remote branch verification failed: expected %s", sha)
	}
	return nil
}

func (r Repo) CreateCommit(ctx context.Context, branch domain.Branch, message string, snapshot domain.Snapshot, expected domain.CommitSHA, hasExpected bool) (domain.DraftCommit, error) {
	if err := r.ValidateBranch(ctx, branch); err != nil {
		return domain.DraftCommit{}, err
	}
	checked, err := r.CheckedOut(ctx, branch)
	if err != nil {
		return domain.DraftCommit{}, err
	}
	if checked {
		return domain.DraftCommit{}, fmt.Errorf("managed branch %s is checked out in a worktree", branch)
	}
	if err = r.checkHooks(ctx); err != nil {
		return domain.DraftCommit{}, err
	}
	actual, exists, err := r.Ref(ctx, branch)
	if err != nil {
		return domain.DraftCommit{}, err
	}
	if exists != hasExpected || actual != expected {
		return domain.DraftCommit{}, ErrRefConflict
	}
	parent := expected
	parentTree := expected
	if !exists {
		head, err := run(ctx, r.Root, nil, nil, "rev-parse", "--verify", "HEAD")
		if err == nil {
			parent = domain.CommitSHA(strings.TrimSpace(string(head)))
			parentTree = parent
		} else {
			tree, err := run(ctx, r.Root, nil, []byte{}, "hash-object", "-t", "tree", "-w", "--stdin")
			if err != nil {
				return domain.DraftCommit{}, err
			}
			parentTree = domain.CommitSHA(strings.TrimSpace(string(tree)))
		}
	}
	indexFile, err := os.CreateTemp("", "gitform-index-")
	if err != nil {
		return domain.DraftCommit{}, err
	}
	indexPath := indexFile.Name()
	if err = indexFile.Close(); err != nil {
		return domain.DraftCommit{}, errors.Join(err, os.Remove(indexPath))
	}
	_ = os.Remove(indexPath)
	defer func() { _ = os.Remove(indexPath) }()
	env := []string{"GIT_INDEX_FILE=" + indexPath}
	if _, err = run(ctx, r.Root, env, nil, "read-tree", string(parentTree)); err != nil {
		return domain.DraftCommit{}, err
	}
	format, err := run(ctx, r.Root, nil, nil, "rev-parse", "--show-object-format")
	if err != nil {
		return domain.DraftCommit{}, err
	}
	zeroSHA := strings.Repeat("0", 40)
	if strings.TrimSpace(string(format)) == "sha256" {
		zeroSHA = strings.Repeat("0", 64)
	}
	for _, file := range snapshot.Files {
		if err := ctx.Err(); err != nil {
			return domain.DraftCommit{}, err
		}
		mode, object := "0", zeroSHA
		if file.Exists {
			blob, err := run(ctx, r.Root, nil, file.Content, "hash-object", "-w", "--stdin", "--path="+file.Path)
			if err != nil {
				return domain.DraftCommit{}, err
			}
			object = strings.TrimSpace(string(blob))
			mode = file.Mode
		}
		record := []byte(mode + " " + object + "\t" + file.Path + "\x00")
		if _, err = run(ctx, r.Root, env, record, "update-index", "-z", "--index-info"); err != nil {
			return domain.DraftCommit{}, err
		}
	}
	treeBytes, err := run(ctx, r.Root, env, nil, "write-tree")
	if err != nil {
		return domain.DraftCommit{}, err
	}
	tree := domain.TreeSHA(strings.TrimSpace(string(treeBytes)))
	args := []string{"commit-tree", string(tree)}
	if parent != "" {
		args = append(args, "-p", string(parent))
	}
	if signed, _ := run(ctx, r.Root, nil, nil, "config", "--bool", "--get", "commit.gpgsign"); strings.TrimSpace(string(signed)) == "true" {
		args = append(args, "-S")
	}
	args = append(args, "-m", message)
	shaBytes, err := run(ctx, r.Root, nil, nil, args...)
	if err != nil {
		return domain.DraftCommit{}, err
	}
	sha := domain.CommitSHA(strings.TrimSpace(string(shaBytes)))
	return domain.DraftCommit{SHA: sha, Tree: tree, Parent: parent, ExpectedOld: expected, HadOldRef: hasExpected}, nil
}

func (r Repo) UpdateRef(ctx context.Context, branch domain.Branch, draft domain.DraftCommit) error {
	old := string(draft.ExpectedOld)
	if !draft.HadOldRef {
		format, err := run(ctx, r.Root, nil, nil, "rev-parse", "--show-object-format")
		if err != nil {
			return err
		}
		length := 40
		if strings.TrimSpace(string(format)) == "sha256" {
			length = 64
		}
		old = strings.Repeat("0", length)
	}
	_, err := run(ctx, r.Root, nil, nil, "update-ref", "refs/heads/"+string(branch), string(draft.SHA), old)
	if err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && ce.ExitCode == 1 {
			return ErrRefConflict
		}
		return err
	}
	return nil
}

func (r Repo) checkHooks(ctx context.Context) error {
	hookDir := ""
	if b, err := run(ctx, r.Root, nil, nil, "config", "--path", "--get", "core.hooksPath"); err == nil {
		hookDir = strings.TrimSpace(string(b))
	}
	for _, name := range []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit"} {
		path := filepath.Join(hookDir, name)
		if hookDir == "" {
			b, err := run(ctx, r.Root, nil, nil, "rev-parse", "--git-path", "hooks/"+name)
			if err != nil {
				return err
			}
			path = strings.TrimSpace(string(b))
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(r.Root, path)
		}
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return fmt.Errorf("git hook %s is enabled and cannot run safely with the isolated snapshot", name)
		}
	}
	return nil
}

func ParseRemote(remoteURL string) (host, owner, name string, err error) {
	u, e := url.Parse(remoteURL)
	if e == nil && u.Host != "" {
		host = u.Host
		path := strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/")
		parts := strings.Split(path, "/")
		if len(parts) < 2 {
			return "", "", "", fmt.Errorf("remote URL does not identify owner and repository")
		}
		return host, parts[len(parts)-2], parts[len(parts)-1], nil
	}
	trimmed := strings.TrimSuffix(remoteURL, ".git")
	parts := strings.Split(trimmed, ":")
	if len(parts) != 2 {
		return "", "", "", fmt.Errorf("unsupported Git remote URL")
	}
	host = strings.TrimPrefix(parts[0], "git@")
	ownerRepo := strings.Split(strings.Trim(parts[1], "/"), "/")
	if len(ownerRepo) < 2 {
		return "", "", "", fmt.Errorf("remote URL does not identify owner and repository")
	}
	return host, ownerRepo[len(ownerRepo)-2], ownerRepo[len(ownerRepo)-1], nil
}
