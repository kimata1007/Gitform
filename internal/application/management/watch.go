package management

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

func (d *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	var watched []string
	var changes <-chan struct{}
	var watchErrors <-chan error
	var stopWatch context.CancelFunc
	defer func() {
		if stopWatch != nil {
			stopWatch()
		}
	}()
	run := func() {
		repos, err := d.store.Repositories(ctx)
		if err != nil {
			slog.Error("list repositories", "error", err)
			return
		}
		directories := make([]string, 0, len(repos))
		worktrees := make(map[string][]string)
		for _, repo := range repos {
			directories = append(directories, filepath.Join(repo.Path, ".gitform"))
			key := repo.CommonDir
			if key == "" {
				key = repo.Path
			}
			worktrees[key] = append(worktrees[key], repo.Path)
		}
		for key, paths := range worktrees {
			lock := d.lock(key)
			if !lock.TryLock() {
				continue
			}
			wg.Go(func() {
				defer lock.Unlock()
				for _, path := range paths {
					if ctx.Err() != nil {
						return
					}
					if err := d.engine.ReconcileRepository(ctx, path); err != nil {
						slog.Error("reconcile repository", "error", err)
					}
				}
			})
		}
		slices.Sort(directories)
		if !slices.Equal(directories, watched) || (changes == nil && len(directories) != 0) {
			if stopWatch != nil {
				stopWatch()
			}
			watchCtx, cancel := context.WithCancel(ctx)
			stopWatch = cancel
			watched = directories
			changes, watchErrors = d.files.Watch(watchCtx, directories)
		}
	}
	run()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		case _, ok := <-changes:
			if ok {
				run()
			} else {
				changes = nil
			}
		case err, ok := <-watchErrors:
			if ok {
				slog.Warn("watch declarations", "error", err)
			} else {
				watchErrors = nil
			}
		}
	}
}
