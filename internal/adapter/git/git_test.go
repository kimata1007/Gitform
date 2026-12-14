package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kimata1007/gitform/internal/domain"
)

func gitTestRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func initGitRepo(t *testing.T, empty bool) string {
	t.Helper()
	root := t.TempDir()
	gitTestRun(t, root, "init", "-q", "-b", "main")
	gitTestRun(t, root, "config", "user.name", "Gitform Test")
	gitTestRun(t, root, "config", "user.email", "test@example.invalid")
	if !empty {
		if err := os.WriteFile(filepath.Join(root, "base.txt"), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitTestRun(t, root, "add", "base.txt")
		gitTestRun(t, root, "commit", "-qm", "base")
	}
	return root
}

func TestCreateCommitPreservesWorktreeAndIndex(t *testing.T) {
	ctx := context.Background()
	root := initGitRepo(t, false)
	repo, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "staged.txt"), []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestRun(t, root, "add", "staged.txt")
	if err = os.WriteFile(filepath.Join(root, "base.txt"), []byte("worktree edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	indexBefore := gitTestRun(t, root, "diff", "--cached", "--binary")
	statusBefore := gitTestRun(t, root, "status", "--porcelain=v1")
	snapshot := domain.Snapshot{Files: []domain.SnapshotFile{{Path: "managed.txt", Content: []byte("managed\n"), Mode: "100644", Exists: true}}}
	draft, err := repo.CreateCommit(ctx, "feature/docs", "feat: managed", snapshot, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.UpdateRef(ctx, "feature/docs", draft); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, root, "diff", "--cached", "--binary"); got != indexBefore {
		t.Fatalf("index changed\nbefore=%q\nafter=%q", indexBefore, got)
	}
	if got := gitTestRun(t, root, "status", "--porcelain=v1"); got != statusBefore {
		t.Fatalf("worktree status changed\nbefore=%q\nafter=%q", statusBefore, got)
	}
	if got := gitTestRun(t, root, "show", "feature/docs:managed.txt"); got != "managed" {
		t.Fatalf("managed file content=%q", got)
	}
	if got := gitTestRun(t, root, "ls-tree", "-r", "--name-only", "feature/docs"); strings.Contains(got, "staged.txt") {
		t.Fatalf("unselected index entry leaked into commit: %q", got)
	}
}

func TestCreateCommitSupportsNewBranchFromEmptyRepository(t *testing.T) {
	ctx := context.Background()
	root := initGitRepo(t, true)
	repo, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := domain.Snapshot{Files: []domain.SnapshotFile{{Path: "first.txt", Content: []byte("first\n"), Mode: "100644", Exists: true}}}
	draft, err := repo.CreateCommit(ctx, "feature/first", "initial", snapshot, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if draft.Parent != "" {
		t.Fatalf("initial commit unexpectedly has parent %s", draft.Parent)
	}
	if err = repo.UpdateRef(ctx, "feature/first", draft); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, root, "show", "feature/first:first.txt"); got != "first" {
		t.Fatalf("content=%q", got)
	}
}

func TestCreateCommitAddsToExistingManagedBranch(t *testing.T) {
	ctx := context.Background()
	root := initGitRepo(t, false)
	repo, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	firstSnapshot := domain.Snapshot{Files: []domain.SnapshotFile{{Path: "first.txt", Content: []byte("first\n"), Mode: "100644", Exists: true}}}
	first, err := repo.CreateCommit(ctx, "feature/series", "first", firstSnapshot, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.UpdateRef(ctx, "feature/series", first); err != nil {
		t.Fatal(err)
	}
	secondSnapshot := domain.Snapshot{Files: []domain.SnapshotFile{{Path: "second.txt", Content: []byte("second\n"), Mode: "100644", Exists: true}}}
	second, err := repo.CreateCommit(ctx, "feature/series", "second", secondSnapshot, first.SHA, true)
	if err != nil {
		t.Fatal(err)
	}
	if second.Parent != first.SHA {
		t.Fatalf("second parent=%s, want %s", second.Parent, first.SHA)
	}
	if err = repo.UpdateRef(ctx, "feature/series", second); err != nil {
		t.Fatal(err)
	}
	if got := gitTestRun(t, root, "show", "feature/series:second.txt"); got != "second" {
		t.Fatalf("second commit content=%q", got)
	}
}

func TestUpdateRefCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	root := initGitRepo(t, false)
	repo, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	old := domain.CommitSHA(gitTestRun(t, root, "rev-parse", "refs/heads/main"))
	snap := domain.Snapshot{Files: []domain.SnapshotFile{{Path: "x", Content: []byte("x"), Mode: "100644", Exists: true}}}
	draft, err := repo.CreateCommit(ctx, "feature/x", "x", snap, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.UpdateRef(ctx, "feature/x", draft); err != nil {
		t.Fatal(err)
	}
	other := draft
	other.SHA = old
	if err = repo.UpdateRef(ctx, "feature/x", other); err == nil {
		t.Fatal("expected compare-and-swap failure")
	}
}
