package management

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/filesystem"
	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/domain"
)

func TestUnregisterWaitsForRepositoryOperation(t *testing.T) {
	root := t.TempDir()
	if output, err := exec.Command("git", "init", "--quiet", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	ctx := t.Context()
	repo, err := (gitadapter.Adapter{}).Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err = store.RegisterRepository(ctx, domain.Repository{Path: repo.RootPath(), CommonDir: repo.CommonDirPath()}); err != nil {
		t.Fatal(err)
	}
	daemon := &Service{store: store, git: gitadapter.Adapter{}, locks: make(map[string]*sync.Mutex)}
	lock := daemon.lock(repo.CommonDirPath())
	lock.Lock()
	result := make(chan Response, 1)
	go func() { result <- daemon.Unregister(ctx, root) }()
	select {
	case response := <-result:
		lock.Unlock()
		t.Fatalf("unregister did not wait for active operation: %+v", response)
	case <-time.After(50 * time.Millisecond):
	}
	lock.Unlock()
	select {
	case response := <-result:
		if !response.OK {
			t.Fatalf("unregister response=%+v", response)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("unregister did not complete after repository operation settled")
	}
}

type recordedReconciler struct {
	started chan string
	advance chan struct{}
}

func (r recordedReconciler) ReconcileRepository(ctx context.Context, path string) error {
	r.started <- path
	select {
	case <-r.advance:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWatchReconcilesBothWorktreesInOneScan(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	common := t.TempDir()
	paths := []string{filepath.Join(common, "first"), filepath.Join(common, "second")}
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Join(path, ".gitform"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := store.RegisterRepository(ctx, domain.Repository{Path: path, CommonDir: common}); err != nil {
			t.Fatal(err)
		}
	}
	engine := recordedReconciler{started: make(chan string, len(paths)), advance: make(chan struct{})}
	service := New(store, filesystem.Adapter{}, gitadapter.Adapter{}, engine)
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.Watch(ctx)
	}()
	defer func() {
		stop()
		<-done
	}()
	for _, want := range paths {
		select {
		case got := <-engine.started:
			if got != want {
				t.Errorf("started %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("worktree %q was skipped", want)
		}
		select {
		case next := <-engine.started:
			t.Fatalf("%s started before %s was released", next, want)
		default:
		}
		engine.advance <- struct{}{}
	}
}
