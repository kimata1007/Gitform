package filesystem

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"

	"github.com/kimata1007/gitform/internal/application"
	"github.com/kimata1007/gitform/internal/domain"
)

type Adapter struct{}

func (Adapter) Discover(ctx context.Context, root string) ([]application.PlanDocument, error) {
	return Discover(ctx, root)
}

func (Adapter) Snapshot(ctx context.Context, root string, doc application.PlanDocument, commit domain.Commit) (domain.Snapshot, error) {
	return Snapshot(ctx, LoadedPlan(doc), root, commit)
}

func (Adapter) VerifySnapshot(ctx context.Context, root string, doc application.PlanDocument, snapshot domain.Snapshot) error {
	return VerifySnapshot(ctx, root, LoadedPlan(doc), snapshot)
}

func (Adapter) Watch(ctx context.Context, paths []string) (<-chan struct{}, <-chan error) {
	changes := make(chan struct{}, 1)
	errs := make(chan error, 1)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		errs <- err
		close(changes)
		close(errs)
		return changes, errs
	}
	for _, path := range paths {
		if err = watcher.Add(path); err != nil {
			_ = watcher.Close()
			errs <- err
			close(changes)
			close(errs)
			return changes, errs
		}
	}
	go func() {
		defer close(changes)
		defer close(errs)
		defer func() { _ = watcher.Close() }()
		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) != 0 {
					select {
					case changes <- struct{}{}:
					default:
					}
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				select {
				case errs <- err:
				default:
				}
			}
		}
	}()
	return changes, errs
}

func (Adapter) Register(ctx context.Context, root, excludePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(root, ".gitform")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf(".gitform must be a real directory")
	}
	return appendExclude(excludePath)
}

func appendExclude(path string) error {
	if info, err := os.Lstat(path); err == nil && (info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return errors.New("git exclude must be a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "/.gitform/" {
			return nil
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		if _, err = f.WriteString("\n"); err != nil {
			return err
		}
	}
	_, err = f.WriteString("\n# Gitform declarations (local only)\n/.gitform/\n")
	return err
}
