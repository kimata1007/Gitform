package filesystem

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kimata1007/gitform/internal/domain"
)

func writePlan(t *testing.T, root, body string) string {
	t.Helper()
	dir := filepath.Join(root, ".gitform")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "feature.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const validYAML = "version: 1\nbranch: feature/docs\ncommits:\n  - id: docs\n    state: ready\n    message: 'docs: update'\n    files:\n      - README.md\n"

func TestLoadRejectsUnknownFieldsAndMultipleDocuments(t *testing.T) {
	for _, body := range []string{validYAML + "unknown: true\n", validYAML + "---\nversion: 1\nbranch: other\n"} {
		t.Run(body[len(body)-10:], func(t *testing.T) {
			root := t.TempDir()
			path := writePlan(t, root, body)
			if _, err := Load(context.Background(), path, root); err == nil {
				t.Fatal("Load accepted invalid YAML")
			}
		})
	}
}

func TestSnapshotDetectsFileAndDeclarationMutation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := writePlan(t, root, validYAML)
	doc, err := Load(ctx, path, root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Snapshot(ctx, doc, root, doc.Plan.Commits[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "README.md"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = VerifySnapshot(ctx, root, doc, snapshot); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("VerifySnapshot after file mutation=%v", err)
	}
	if err = os.WriteFile(filepath.Join(root, "README.md"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(validYAML+"# changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = VerifySnapshot(ctx, root, doc, snapshot); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("VerifySnapshot after declaration mutation=%v", err)
	}
}

func TestSnapshotRejectsSymlinkComponents(t *testing.T) {
	ctx := context.Background()
	for _, parent := range []bool{false, true} {
		t.Run(map[bool]string{false: "leaf", true: "parent"}[parent], func(t *testing.T) {
			root := t.TempDir()
			outside := filepath.Join(t.TempDir(), "outside.txt")
			if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			name := "README.md"
			if parent {
				if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "src")); err != nil {
					t.Skip(err)
				}
				name = "src/outside.txt"
			} else {
				if err := os.Symlink(outside, filepath.Join(root, name)); err != nil {
					t.Skip(err)
				}
			}
			body := "version: 1\nbranch: feature/docs\ncommits:\n  - id: docs\n    state: ready\n    message: docs: update\n    files:\n      - " + name + "\n"
			path := writePlan(t, root, body)
			doc, err := Load(ctx, path, root)
			if err == nil {
				_, err = Snapshot(ctx, doc, root, doc.Plan.Commits[0])
			}
			if err == nil {
				t.Fatal("snapshot followed a symlink")
			}
		})
	}
}

func TestMissingFileSnapshotRepresentsDeletion(t *testing.T) {
	root := t.TempDir()
	path := writePlan(t, root, validYAML)
	doc, err := Load(context.Background(), path, root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Snapshot(context.Background(), doc, root, domain.Commit{ID: "docs", State: domain.CommitReady, Message: "docs", Files: []string{"README.md"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Files) != 1 || snapshot.Files[0].Exists {
		t.Fatalf("snapshot=%+v", snapshot)
	}
}

func TestLoadRejectsGitMetadataTargets(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("local settings"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{".git/config", ".Git/config", ".g?t/config"} {
		t.Run(target, func(t *testing.T) {
			path := writePlan(t, root, strings.ReplaceAll(validYAML, "README.md", target))
			if _, err := Load(t.Context(), path, root); err == nil {
				t.Fatal("accepted a Git metadata target")
			}
		})
	}
}

func TestVerifySnapshotRejectsChangedGlobMembership(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "first.md"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := writePlan(t, root, strings.ReplaceAll(validYAML, "README.md", "'*.md'"))
	doc, err := Load(t.Context(), path, root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Snapshot(t.Context(), doc, root, doc.Plan.Commits[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "second.md"), []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifySnapshot(t.Context(), root, doc, snapshot); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatalf("VerifySnapshot after a new glob match: %v", err)
	}
}
