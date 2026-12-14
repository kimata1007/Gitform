package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type Request struct {
	Action string `json:"action"`
	Path   string `json:"path,omitempty"`
	After  int64  `json:"after,omitempty"`
}

type Response struct {
	OK      bool     `json:"ok"`
	Message string   `json:"message,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}

type Handler func(context.Context, Request) Response

func Paths() (string, string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(base, "gitform")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if err = os.Chmod(dir, 0o700); err != nil {
		return "", "", err
	}
	return filepath.Join(dir, "agent.sock"), filepath.Join(dir, "agent.pid"), nil
}

func Send(ctx context.Context, req Request) (Response, error) {
	sock, _, err := Paths()
	if err != nil {
		return Response{}, err
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = conn.Close() }()
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if err = json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var response Response
	if err = json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&response); err != nil {
		return response, err
	}
	if !response.OK {
		return response, errors.New(response.Message)
	}
	return response, nil
}

func Serve(ctx context.Context, handler Handler) error {
	sock, pid, err := Paths()
	if err != nil {
		return err
	}
	lockPath := filepath.Join(filepath.Dir(sock), "agent.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another Gitform agent owns the lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	if err = os.Remove(sock); err != nil && !os.IsNotExist(err) {
		return err
	}
	listener, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	if err = os.Chmod(sock, 0o600); err != nil {
		_ = listener.Close()
		_ = os.Remove(sock)
		return err
	}
	defer func() { _ = os.Remove(sock) }()
	if err = os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		_ = listener.Close()
		return err
	}
	defer func() { _ = os.Remove(pid) }()
	var conns sync.WaitGroup
	go func() { <-ctx.Done(); _ = listener.Close() }()
	for {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			if ctx.Err() != nil {
				conns.Wait()
				return nil
			}
			return acceptErr
		}
		conns.Add(1)
		go func(c net.Conn) {
			defer conns.Done()
			defer func() { _ = c.Close() }()
			serveConn(ctx, c, handler)
		}(conn)
	}
}

func serveConn(ctx context.Context, c net.Conn, handler Handler) {
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	decoder := json.NewDecoder(io.LimitReader(c, 1<<20))
	var req Request
	if err := decoder.Decode(&req); err != nil {
		_ = json.NewEncoder(c).Encode(Response{Message: err.Error()})
		return
	}
	response := handler(ctx, req)
	_ = json.NewEncoder(c).Encode(response)
}
