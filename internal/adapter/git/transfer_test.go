package git

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kimata1007/gitform/internal/domain"
)

func TestPackTransfersCommitIntoIndependentObjectStore(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := run(ctx, root, nil, nil, "init", "--quiet", "--object-format=sha1"); err != nil {
		t.Fatal(err)
	}
	out, err := run(ctx, root, nil, nil, "-c", "user.name=Transfer test", "-c", "user.email=gitform@example.invalid", "commit", "--allow-empty", "--quiet", "-m", "root")
	if err != nil {
		t.Fatalf("commit: %s: %v", out, err)
	}
	repo, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	branch, err := run(ctx, root, nil, nil, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	head, found, err := repo.Ref(ctx, domain.Branch(strings.TrimSpace(string(branch))))
	if err != nil || !found {
		t.Fatalf("read local head: found=%t err=%v", found, err)
	}
	if _, err := ExportPack(ctx, repo, head, 1); err == nil {
		t.Fatal("export accepted a pack above the limit")
	}
	pack, err := ExportPack(ctx, repo, head, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}

	received, cleanup, err := ReceivePack(ctx, nil, "https://github.com/example/gitform.git", head, pack)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cleanup(); err != nil {
			t.Error(err)
		}
	})
	if obj, err := received.CommitObject(ctx, head); err != nil || obj.SHA != head {
		t.Fatalf("read received head: object=%+v err=%v", obj, err)
	}
	pack[len(pack)-1] ^= 1
	if _, cleanup, err := ReceivePack(ctx, nil, "https://github.com/example/gitform.git", head, pack); err == nil {
		_ = cleanup()
		t.Fatal("received a corrupted pack")
	}
}
