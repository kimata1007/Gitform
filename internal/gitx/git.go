package gitx

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Repo struct{ Root, Common string }

func run(dir string, env []string, args ...string) ([]byte, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	var out, stderr bytes.Buffer
	c.Stdout = &out
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.Bytes(), nil
}
func Open(path string) (*Repo, error) {
	b, e := run(path, nil, "rev-parse", "--show-toplevel")
	if e != nil {
		return nil, e
	}
	root := strings.TrimSpace(string(b))
	b, e = run(root, nil, "rev-parse", "--git-common-dir")
	if e != nil {
		return nil, e
	}
	common := strings.TrimSpace(string(b))
	if !filepath.IsAbs(common) {
		common = filepath.Join(root, common)
	}
	return &Repo{Root: root, Common: filepath.Clean(common)}, nil
}
func (r *Repo) Run(args ...string) ([]byte, error) { return run(r.Root, nil, args...) }
func (r *Repo) Ref(branch string) (string, bool, error) {
	b, e := r.Run("show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	if e != nil {
		var exitErr *exec.ExitError
		if errors.As(e, &exitErr) && exitErr.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, e
	}
	b, e = r.Run("rev-parse", "--verify", "refs/heads/"+branch)
	if e != nil {
		return "", false, e
	}
	return strings.TrimSpace(string(b)), true, nil
}
func (r *Repo) RejectCheckedOut(branch string) error {
	b, e := r.Run("worktree", "list", "--porcelain")
	if e != nil {
		return e
	}
	target := "refs/heads/" + branch
	lines := strings.Split(string(b), "\n")
	for i := 0; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "worktree ") {
			path := strings.TrimPrefix(lines[i], "worktree ")
			for j := i + 1; j < len(lines) && lines[j] != ""; j++ {
				if lines[j] == "branch "+target {
					return fmt.Errorf("refusing to update %s: checked out in worktree %s", branch, path)
				}
			}
		}
	}
	return nil
}
func hashFile(data []byte) [32]byte { return sha256.Sum256(data) }
func verifyParents(root, name string) error {
	cursor := root
	parent := filepath.Dir(name)
	if parent == "." {
		return nil
	}
	for _, part := range strings.Split(parent, string(filepath.Separator)) {
		cursor = filepath.Join(cursor, part)
		info, err := os.Lstat(cursor)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink path components are not supported: %s", cursor)
		}
		if !info.IsDir() {
			return fmt.Errorf("parent path is not a directory: %s", cursor)
		}
	}
	return nil
}
func (r *Repo) Commit(branch, id, message string, files []string, expected string, beforeUpdate func(string, string) error) (string, string, error) {
	if err := r.RejectCheckedOut(branch); err != nil {
		return "", "", err
	}
	if err := r.verifyCommitHooks(); err != nil {
		return "", "", err
	}
	current, exists, err := r.Ref(branch)
	if err != nil {
		return "", "", err
	}
	if exists && current != expected {
		return "", "", fmt.Errorf("branch moved: expected %s, found %s", expected, current)
	}
	if !exists && expected != "" {
		return "", "", fmt.Errorf("branch disappeared")
	}
	parent := expected
	parentTree := expected
	if parent == "" {
		b, e := r.Run("rev-parse", "--verify", "HEAD")
		if e == nil {
			parent = strings.TrimSpace(string(b))
			parentTree = parent
		} else {
			c := exec.Command("git", "hash-object", "-t", "tree", "-w", "--stdin")
			c.Dir = r.Root
			c.Stdin = strings.NewReader("")
			var out, stderr bytes.Buffer
			c.Stdout = &out
			c.Stderr = &stderr
			if e = c.Run(); e != nil {
				return "", "", fmt.Errorf("create empty initial tree: %w: %s", e, stderr.String())
			}
			parentTree = strings.TrimSpace(out.String())
		}
	}
	before := map[string][32]byte{}
	contents := map[string][]byte{}
	modes := map[string]string{}
	present := map[string]bool{}
	for _, name := range files {
		if e := verifyParents(r.Root, name); e != nil {
			return "", "", e
		}
		p := filepath.Join(r.Root, name)
		info, e := os.Lstat(p)
		if os.IsNotExist(e) {
			before[name] = hashFile(nil)
			present[name] = false
			continue
		}
		if e != nil {
			return "", "", e
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("unsupported file type: %s", name)
		}
		data, e := os.ReadFile(p)
		if e != nil {
			return "", "", e
		}
		before[name] = hashFile(data)
		present[name] = true
		contents[name] = data
		mode := "100644"
		if info.Mode().Perm()&0111 != 0 {
			mode = "100755"
		}
		modes[name] = mode
	}
	idx, e := os.CreateTemp("", "gitform-index-")
	if e != nil {
		return "", "", e
	}
	idxPath := idx.Name()
	idx.Close()
	os.Remove(idxPath)
	defer os.Remove(idxPath)
	env := []string{"GIT_INDEX_FILE=" + idxPath}
	if _, e = run(r.Root, env, "read-tree", parentTree); e != nil {
		return "", "", e
	}
	// Write blobs from the captured snapshot, then install exact paths in the temporary index.
	for _, name := range files {
		data, ok := contents[name]
		mode, blob := "0", strings.Repeat("0", 40)
		if format, e := r.Run("rev-parse", "--show-object-format"); e == nil && strings.TrimSpace(string(format)) == "sha256" {
			blob = strings.Repeat("0", 64)
		}
		if ok {
			c := exec.Command("git", "hash-object", "-w", "--stdin", "--path="+name)
			c.Dir = r.Root
			c.Stdin = bytes.NewReader(data)
			var out, stderr bytes.Buffer
			c.Stdout = &out
			c.Stderr = &stderr
			if e := c.Run(); e != nil {
				return "", "", fmt.Errorf("git hash-object: %w: %s", e, stderr.String())
			}
			blob = strings.TrimSpace(out.String())
			mode = modes[name]
		}
		// NUL-delimited index-info records safely support unusual but valid path names.
		input := []byte(mode + " " + blob + "\t" + name + "\x00")
		c := exec.Command("git", "update-index", "-z", "--index-info")
		c.Dir = r.Root
		c.Env = append(os.Environ(), env...)
		c.Stdin = bytes.NewReader(input)
		var stderr bytes.Buffer
		c.Stderr = &stderr
		if e := c.Run(); e != nil {
			return "", "", fmt.Errorf("git update-index: %w: %s", e, stderr.String())
		}
	}
	for _, name := range files {
		if e := verifyParents(r.Root, name); e != nil {
			return "", "", e
		}
		p := filepath.Join(r.Root, name)
		info, e := os.Lstat(p)
		if os.IsNotExist(e) {
			if present[name] {
				return "", "", fmt.Errorf("file changed during snapshot: %s", name)
			}
			continue
		}
		if e != nil {
			return "", "", e
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("file changed type during snapshot: %s", name)
		}
		if !present[name] {
			return "", "", fmt.Errorf("file appeared during snapshot: %s", name)
		}
		mode := "100644"
		if info.Mode().Perm()&0111 != 0 {
			mode = "100755"
		}
		if mode != modes[name] {
			return "", "", fmt.Errorf("file mode changed during snapshot: %s", name)
		}
		data, e := os.ReadFile(p)
		if e != nil {
			return "", "", e
		}
		if hashFile(data) != before[name] {
			return "", "", fmt.Errorf("file changed during snapshot: %s", name)
		}
	}
	treeB, e := run(r.Root, env, "write-tree")
	if e != nil {
		return "", "", e
	}
	tree := strings.TrimSpace(string(treeB))
	commitArgs := []string{"commit-tree", tree}
	if parent != "" {
		commitArgs = append(commitArgs, "-p", parent)
	}
	if signed, _ := r.Run("config", "--bool", "--get", "commit.gpgsign"); strings.TrimSpace(string(signed)) == "true" {
		commitArgs = append(commitArgs, "-S")
	}
	commitArgs = append(commitArgs, "-m", message)
	commitB, e := run(r.Root, nil, commitArgs...)
	if e != nil {
		return "", "", e
	}
	sha := strings.TrimSpace(string(commitB))
	if beforeUpdate != nil {
		if e = beforeUpdate(sha, tree); e != nil {
			return "", "", e
		}
	}
	old := expected
	if !exists {
		old = ""
	}
	if _, e = run(r.Root, nil, "update-ref", "refs/heads/"+branch, sha, old); e != nil {
		return "", "", e
	}
	return sha, tree, nil
}
func (r *Repo) Push(remote, branch, sha string) error {
	if strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\n\r") {
		return fmt.Errorf("invalid remote")
	}
	pushURLs, err := run(r.Root, nil, "remote", "get-url", "--push", "--all", remote)
	if err != nil {
		return fmt.Errorf("remote %q is not configured in this repository", remote)
	}
	if len(strings.Fields(string(pushURLs))) != 1 {
		return fmt.Errorf("remote %q has multiple push URLs, which Gitform does not support safely", remote)
	}
	// Ref is explicit and git performs a normal fast-forward update (never force).
	_, e := run(r.Root, nil, "push", remote, sha+":refs/heads/"+branch)
	if e != nil {
		return e
	}
	remoteSHA, e := r.RemoteSHA(remote, branch)
	if e != nil {
		return e
	}
	if remoteSHA != sha {
		return fmt.Errorf("remote branch verification failed: expected %s", sha)
	}
	return nil
}

func (r *Repo) ValidateBranch(branch string) error {
	_, err := run(r.Root, nil, "check-ref-format", "--branch", branch)
	return err
}
func (r *Repo) IsAncestor(ancestor, descendant string) bool {
	_, err := r.Run("merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

func (r *Repo) RemoteSHA(remote, branch string) (string, error) {
	urls, e := run(r.Root, nil, "remote", "get-url", "--push", "--all", remote)
	if e != nil {
		return "", fmt.Errorf("remote %q is not configured in this repository", remote)
	}
	fields := strings.Fields(string(urls))
	if len(fields) > 1 {
		return "", fmt.Errorf("remote %q has multiple push URLs, which Gitform does not support safely", remote)
	}
	if len(fields) == 0 {
		return "", nil
	}
	b, e := run(r.Root, nil, "ls-remote", "--", fields[0], "refs/heads/"+branch)
	if e != nil {
		return "", e
	}
	result := strings.Fields(string(b))
	if len(result) == 0 {
		return "", nil
	}
	return result[0], nil
}

func (r *Repo) verifyCommitHooks() error {
	hookDir := ""
	if configured, err := r.Run("config", "--path", "--get", "core.hooksPath"); err == nil {
		hookDir = strings.TrimSpace(string(configured))
	}
	for _, hook := range []string{"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit"} {
		path := ""
		if hookDir != "" {
			path = filepath.Join(hookDir, hook)
		} else {
			b, err := r.Run("rev-parse", "--git-path", "hooks/"+hook)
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
		if info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return fmt.Errorf("Git hook %s is installed; Gitform cannot safely run it against an isolated snapshot", hook)
		}
	}
	return nil
}
