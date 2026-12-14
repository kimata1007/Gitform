package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	gitadapter "github.com/kimata1007/gitform/internal/adapter/git"
	"github.com/kimata1007/gitform/internal/adapter/sqlite"
	"github.com/kimata1007/gitform/internal/domain"
)

func TestAgentStartsAndStopsThroughIPC(t *testing.T) {
	config, err := os.MkdirTemp("/tmp", "gf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(config) })
	t.Setenv("HOME", config)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(config, ".config"))
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	serveErr := make(chan error, 1)
	go func() { serveErr <- Serve() }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		response, err := Send(Request{Action: "ping"})
		if err == nil && response.Message == "running" {
			break
		}
		select {
		case err = <-serveErr:
			t.Fatalf("agent stopped during startup: %v", err)
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	response, err := Send(Request{Action: "ping"})
	if err != nil || response.Message != "running" {
		t.Fatalf("agent did not become ready: response=%+v err=%v", response, err)
	}
	if _, err = Send(Request{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-serveErr:
		if err != nil {
			t.Fatalf("Serve()=%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("agent did not stop after IPC request")
	}
	sock, _, err := Paths()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("agent socket still exists after shutdown: %v", err)
	}
}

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
	daemon := &daemon{store: store, git: gitadapter.Adapter{}, locks: make(map[string]*sync.Mutex)}
	lock := daemon.lock(repo.CommonDirPath())
	lock.Lock()
	result := make(chan Response, 1)
	go func() { result <- daemon.unregister(ctx, root) }()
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
