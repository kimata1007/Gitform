package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startTestServer(t *testing.T, handler Handler) (context.CancelFunc, <-chan error, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, handler) }()
	sock, _, err := Paths()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err = os.Stat(sock); err == nil {
			return cancel, done, sock
		}
		select {
		case serveErr := <-done:
			cancel()
			t.Fatalf("server stopped before listening: %v", serveErr)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	t.Fatal("server did not create its socket")
	return nil, nil, ""
}

func setTestConfig(t *testing.T) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "gf-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
}

func stopTestServer(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestServeSendAndPrivateSocket(t *testing.T) {
	setTestConfig(t)
	cancel, done, sock := startTestServer(t, func(_ context.Context, request Request) Response {
		return Response{OK: true, Message: request.Action}
	})
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode=%o, want 600", info.Mode().Perm())
	}
	response, err := Send(context.Background(), Request{Action: "ping"})
	if err != nil || response.Message != "ping" {
		t.Fatalf("Send()=(%+v,%v)", response, err)
	}
	stopTestServer(t, cancel, done)
}

func TestSecondServerDoesNotRemoveLiveSocket(t *testing.T) {
	setTestConfig(t)
	cancel, done, sock := startTestServer(t, func(_ context.Context, _ Request) Response {
		return Response{OK: true, Message: "first"}
	})
	if err := Serve(context.Background(), func(context.Context, Request) Response { return Response{} }); err == nil || !strings.Contains(err.Error(), "owns the lock") {
		t.Fatalf("second Serve() error=%v, want lock error", err)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("live socket was removed by second server: %v", err)
	}
	response, err := Send(context.Background(), Request{Action: "ping"})
	if err != nil || response.Message != "first" {
		t.Fatalf("first server after lock collision=(%+v,%v)", response, err)
	}
	stopTestServer(t, cancel, done)
}

func TestServeRejectsMalformedRequest(t *testing.T) {
	setTestConfig(t)
	cancel, done, sock := startTestServer(t, func(context.Context, Request) Response {
		t.Fatal("malformed request reached handler")
		return Response{}
	})
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write([]byte("{not-json}\n")); err != nil {
		t.Fatal(err)
	}
	var response Response
	if err = json.NewDecoder(conn).Decode(&response); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if response.OK || response.Message == "" {
		t.Fatalf("malformed request response=%+v", response)
	}
	stopTestServer(t, cancel, done)
}

func TestSendHonorsContextCancellation(t *testing.T) {
	setTestConfig(t)
	release := make(chan struct{})
	cancelServer, done, _ := startTestServer(t, func(context.Context, Request) Response {
		<-release
		return Response{OK: true}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := Send(ctx, Request{Action: "slow"})
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "closed network connection")) {
		t.Fatalf("Send() error=%v, want context cancellation", err)
	}
	close(release)
	stopTestServer(t, cancelServer, done)
}

func TestPathsKeepLockInsideConfigDirectory(t *testing.T) {
	setTestConfig(t)
	sock, pid, err := Paths()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(sock) != filepath.Dir(pid) || filepath.Base(sock) != "agent.sock" || filepath.Base(pid) != "agent.pid" {
		t.Fatalf("Paths()=(%q,%q)", sock, pid)
	}
}
