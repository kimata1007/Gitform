package filesystem

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/sys/unix"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type yamlCommit struct {
	ID      string   `yaml:"id"`
	State   string   `yaml:"state"`
	Message string   `yaml:"message"`
	Files   []string `yaml:"files"`
}

type yamlPush struct {
	State  string `yaml:"state"`
	Remote string `yaml:"remote"`
}

type yamlPR struct {
	State string `yaml:"state"`
	Title string `yaml:"title"`
	Base  string `yaml:"base"`
	Body  string `yaml:"body"`
}

type yamlPlan struct {
	Version int          `yaml:"version"`
	Branch  string       `yaml:"branch"`
	Commits []yamlCommit `yaml:"commits"`
	Push    *yamlPush    `yaml:"push"`
	PR      *yamlPR      `yaml:"pr"`
}

type LoadedPlan = application.PlanDocument

var ErrSnapshotChanged = errors.New("snapshot changed while reading")

func Discover(ctx context.Context, root string) ([]LoadedPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, ".gitform")
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf(".gitform must be a real directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]LoadedPlan, 0)
	branches := map[domain.Branch]string{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.IsDir() || (!strings.HasSuffix(entry.Name(), ".yaml") && !strings.HasSuffix(entry.Name(), ".yml")) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		file, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !file.Mode().IsRegular() || file.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("declaration must be a regular file: %s", path)
		}
		loaded, err := Load(ctx, path, root)
		if err != nil {
			return nil, err
		}
		if old, ok := branches[loaded.Plan.Branch]; ok {
			return nil, fmt.Errorf("multiple plans manage branch %q (%s, %s)", loaded.Plan.Branch, old, entry.Name())
		}
		branches[loaded.Plan.Branch] = entry.Name()
		out = append(out, loaded)
	}
	return out, nil
}

func Load(ctx context.Context, path, root string) (LoadedPlan, error) {
	if err := ctx.Err(); err != nil {
		return LoadedPlan{}, err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return LoadedPlan{}, fmt.Errorf("declaration path escapes repository")
	}
	b, _, exists, err := readNoFollow(ctx, root, filepath.ToSlash(rel))
	if err != nil {
		return LoadedPlan{}, err
	}
	if !exists {
		return LoadedPlan{}, os.ErrNotExist
	}
	if err := ctx.Err(); err != nil {
		return LoadedPlan{}, err
	}
	doc, err := DecodePlan(path, b)
	if err != nil {
		return LoadedPlan{}, err
	}
	for i, c := range doc.Plan.Commits {
		if err := validatePaths(root, c.Files); err != nil {
			return LoadedPlan{}, fmt.Errorf("%s commits[%d]: %w", path, i, err)
		}
	}
	return doc, nil
}

func DecodePlan(path string, b []byte) (LoadedPlan, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(b))
	decoder.KnownFields(true)
	var raw yamlPlan
	if err := decoder.Decode(&raw); err != nil {
		return LoadedPlan{}, fmt.Errorf("parse %s: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return LoadedPlan{}, fmt.Errorf("%s: exactly one YAML document is allowed", path)
	}
	p := domain.Plan{Version: raw.Version, Branch: domain.Branch(raw.Branch), Commits: make([]domain.Commit, 0, len(raw.Commits))}
	for _, c := range raw.Commits {
		p.Commits = append(p.Commits, domain.Commit{ID: domain.CommitID(c.ID), State: domain.CommitState(c.State), Message: c.Message, Files: append([]string(nil), c.Files...)})
	}
	if raw.Push != nil {
		p.Push = &domain.Push{State: domain.PushState(raw.Push.State), Remote: raw.Push.Remote}
	}
	if raw.PR != nil {
		p.PullRequest = &domain.PullRequest{State: domain.PullRequestState(raw.PR.State), Title: raw.PR.Title, Base: raw.PR.Base, Body: raw.PR.Body}
	}
	if err := p.Validate(); err != nil {
		return LoadedPlan{}, fmt.Errorf("%s: %w", path, err)
	}
	sum := sha256.Sum256(b)
	return LoadedPlan{Plan: p, Path: path, Bytes: b, Hash: hex.EncodeToString(sum[:])}, nil
}

func validateTarget(name string) error {
	if filepath.IsAbs(name) || filepath.Clean(name) != name || name == "." || name == "" || strings.ContainsRune(name, 0) {
		return fmt.Errorf("unsafe file path %q", name)
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, ".gitform") {
			return fmt.Errorf("unsafe or managed file path %q", name)
		}
	}
	return nil
}

func validatePaths(root string, paths []string) error {
	for _, name := range paths {
		if err := validateTarget(name); err != nil {
			return err
		}
		matches, err := filepath.Glob(filepath.Join(root, name))
		if err != nil {
			return fmt.Errorf("invalid glob %q: %w", name, err)
		}
		if len(matches) == 0 {
			if strings.ContainsAny(name, "*?[") {
				return fmt.Errorf("file pattern %q matched nothing", name)
			}
			continue
		}
		for _, match := range matches {
			rel, err := filepath.Rel(root, match)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("pattern escapes repository: %q", name)
			}
			if err := validateTarget(rel); err != nil {
				return err
			}
			cursor := root
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				cursor = filepath.Join(cursor, part)
				info, err := os.Lstat(cursor)
				if err != nil {
					return err
				}
				if info.Mode()&fs.ModeSymlink != 0 {
					return fmt.Errorf("symlink path components are not supported: %s", cursor)
				}
				if cursor != match && !info.IsDir() {
					return fmt.Errorf("parent path is not a directory: %s", cursor)
				}
				if cursor == match && !info.Mode().IsRegular() {
					return fmt.Errorf("only regular files are supported: %s", cursor)
				}
			}
		}
	}
	return nil
}

func Snapshot(ctx context.Context, l LoadedPlan, root string, commit domain.Commit) (domain.Snapshot, error) {
	rel, err := filepath.Rel(root, l.Path)
	if err != nil {
		return domain.Snapshot{}, err
	}
	decl, _, exists, err := readNoFollow(ctx, root, filepath.ToSlash(rel))
	if err != nil {
		return domain.Snapshot{}, err
	}
	if !exists {
		return domain.Snapshot{}, os.ErrNotExist
	}
	declHash := sha256.Sum256(decl)
	if !bytes.Equal(decl, l.Bytes) {
		return domain.Snapshot{}, ErrSnapshotChanged
	}
	paths, err := snapshotPaths(root, commit.Files)
	if err != nil {
		return domain.Snapshot{}, err
	}
	files := make([]domain.SnapshotFile, 0, len(paths))
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return domain.Snapshot{}, err
		}
		file := domain.SnapshotFile{Path: name}
		data, mode, exists, err := readNoFollow(ctx, root, name)
		if os.IsNotExist(err) {
			file.SHA256 = sha256.Sum256(nil)
			files = append(files, file)
			continue
		}
		if err != nil {
			return domain.Snapshot{}, err
		}
		if !exists {
			file.SHA256 = sha256.Sum256(nil)
			files = append(files, file)
			continue
		}
		file.Content = data
		file.Exists = true
		file.Mode = "100644"
		if mode.Perm()&0o111 != 0 {
			file.Mode = "100755"
		}
		file.SHA256 = sha256.Sum256(data)
		files = append(files, file)
	}
	snapshot := domain.Snapshot{DeclarationSHA256: declHash, Patterns: slices.Clone(commit.Files), Files: files}
	if err = VerifySnapshot(ctx, root, l, snapshot); err != nil {
		return domain.Snapshot{}, err
	}
	return snapshot, nil
}

func snapshotPaths(root string, patterns []string) ([]string, error) {
	set := map[string]struct{}{}
	for _, pattern := range patterns {
		if err := validateTarget(pattern); err != nil {
			return nil, err
		}
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 && !strings.ContainsAny(pattern, "*?[") {
			matches = []string{filepath.Join(root, pattern)}
		}
		for _, match := range matches {
			rel, err := filepath.Rel(root, match)
			if err != nil {
				return nil, err
			}
			if err := validateTarget(rel); err != nil {
				return nil, err
			}
			set[filepath.ToSlash(rel)] = struct{}{}
		}
	}
	paths := make([]string, 0, len(set))
	for name := range set {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	return paths, nil
}

func VerifySnapshot(ctx context.Context, root string, loaded LoadedPlan, snapshot domain.Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rel, err := filepath.Rel(root, loaded.Path)
	if err != nil {
		return err
	}
	declaration, _, exists, err := readNoFollow(ctx, root, filepath.ToSlash(rel))
	if err != nil {
		return err
	}
	if !exists {
		return ErrSnapshotChanged
	}
	if !bytes.Equal(declaration, loaded.Bytes) || sha256.Sum256(declaration) != snapshot.DeclarationSHA256 {
		return ErrSnapshotChanged
	}
	paths, err := snapshotPaths(root, snapshot.Patterns)
	if err != nil {
		return err
	}
	if len(paths) != len(snapshot.Files) {
		return ErrSnapshotChanged
	}
	for i, path := range paths {
		if path != snapshot.Files[i].Path {
			return ErrSnapshotChanged
		}
	}
	for _, file := range snapshot.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, mode, exists, err := readNoFollow(ctx, root, file.Path)
		if os.IsNotExist(err) {
			if file.Exists {
				return ErrSnapshotChanged
			}
			continue
		}
		if err != nil {
			return err
		}
		if !exists {
			return ErrSnapshotChanged
		}
		gitMode := "100644"
		if mode.Perm()&0o111 != 0 {
			gitMode = "100755"
		}
		if !file.Exists || gitMode != file.Mode || sha256.Sum256(data) != file.SHA256 || !bytes.Equal(data, file.Content) {
			return ErrSnapshotChanged
		}
	}
	return nil
}

// readNoFollow opens each path component relative to an already-opened
// directory so symlink swaps cannot redirect snapshots outside the repository.
func readNoFollow(ctx context.Context, root, relative string) ([]byte, os.FileMode, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, false, err
	}
	parts := strings.Split(filepath.ToSlash(relative), "/")
	if len(parts) == 0 || parts[0] == "" {
		return nil, 0, false, fmt.Errorf("invalid snapshot path %q", relative)
	}
	rootFD, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = unix.Close(rootFD) }()
	parentFD := rootFD
	opened := make([]int, 0, len(parts)-1)
	defer func() {
		for _, fd := range opened {
			_ = unix.Close(fd)
		}
	}()
	for _, part := range parts[:len(parts)-1] {
		fd, e := unix.Openat(parentFD, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		if e != nil {
			return nil, 0, false, e
		}
		opened = append(opened, fd)
		parentFD = fd
	}
	fd, err := unix.Openat(parentFD, parts[len(parts)-1], unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, false, err
	}
	f := os.NewFile(uintptr(fd), relative)
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("unsupported file type: %s", relative)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, false, err
	}
	if err = ctx.Err(); err != nil {
		return nil, 0, false, err
	}
	return data, info.Mode().Perm(), true, nil
}
