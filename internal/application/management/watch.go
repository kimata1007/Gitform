package management

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

func (d *Service) Watch(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	run := func() {
		repos, err := d.store.Repositories(ctx)
		if err != nil {
			slog.Error("list repositories", "error", err)
			return
		}
		for _, repo := range repos {
			key := repo.CommonDir
			if key == "" {
				key = repo.Path
			}
			lock := d.lock(key)
			if !lock.TryLock() {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer lock.Unlock()
				if err := d.engine.ReconcileRepository(ctx, repo.Path); err != nil {
					slog.Error("reconcile repository", "error", err)
				}
			}()
		}
	}
	run()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}
