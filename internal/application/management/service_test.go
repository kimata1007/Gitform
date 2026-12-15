package management

import (
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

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
