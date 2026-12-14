package ipc

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
)

type Request struct {
	Action string `json:"action"`
	Path string `json:"path,omitempty"`
	After int64 `json:"after,omitempty"`
}

type Response struct {
	OK bool `json:"ok"`
	Message string `json:"message,omitempty"`
	Lines []string `json:"lines,omitempty"`
}

type Handler func(context.Context, Request) Response

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func Paths() (string, string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(base, "gitform")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", "", err
	}
	return filepath.Join(dir, "agent.lock"), filepath.Join(dir, "agent.pid"), nil
}

func tlsConfig(server bool) (*tls.Config, error) {
	prefix := "GITFORM_CLIENT_TLS_"
	caKey := prefix + "CA_FILE"
	if server {
		prefix = "GITFORM_TLS_"
		caKey = prefix + "CLIENT_CA_FILE"
	}
	cert, err := tls.LoadX509KeyPair(os.Getenv(prefix+"CERT_FILE"), os.Getenv(prefix+"KEY_FILE"))
	if err != nil {
		return nil, fmt.Errorf("load TLS identity: %w", err)
	}
	pem, err := os.ReadFile(os.Getenv(caKey))
	if err != nil {
		return nil, fmt.Errorf("load TLS CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("invalid TLS CA")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if server {
		config.ClientAuth = tls.RequireAndVerifyClientCert
		config.ClientCAs = pool
	} else {
		config.RootCAs = pool
	}
	return config, nil
}

func Send(ctx context.Context, req Request) (Response, error) {
	config, err := tlsConfig(false)
	if err != nil {
		return Response{}, err
	}
	base, err := url.Parse(env("GITFORM_API_URL", "https://localhost:"+env("GITFORM_PORT", "8443")))
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return Response{}, errors.New("GITFORM_API_URL must be an HTTPS URL")
	}
	if req.Path == "." {
		req.Path, err = os.Getwd()
		if err != nil {
			return Response{}, err
		}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	endpoint := strings.TrimRight(base.String(), "/") + "/api/v1/" + url.PathEscape(req.Action)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Response{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{TLSClientConfig: config}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout: 35 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	result, err := client.Do(request)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = result.Body.Close() }()
	var response Response
	if err := json.NewDecoder(io.LimitReader(result.Body, 1<<20)).Decode(&response); err != nil {
		return response, err
	}
	if result.StatusCode != http.StatusOK || !response.OK {
		return response, fmt.Errorf("API status %d: %s", result.StatusCode, response.Message)
	}
	return response, nil
}

func router(handler Handler) *echo.Echo {
	e := echo.New()
	e.GET("/health", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, Response{OK: true})
	})
	for _, action := range []string{"ping", "stop", "register", "unregister", "validate", "status", "events", "logs"} {
		e.POST("/api/v1/"+action, func(c *echo.Context) error {
			var req Request
			reader := http.MaxBytesReader(c.Response(), c.Request().Body, 1<<20)
			decoder := json.NewDecoder(reader)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&req); err != nil {
				return c.JSON(http.StatusBadRequest, Response{Message: "invalid request"})
			}
			if err := decoder.Decode(new(any)); err != io.EOF {
				return c.JSON(http.StatusBadRequest, Response{Message: "invalid request"})
			}
			req.Action = action
			switch action {
			case "register", "unregister", "validate", "status", "events":
				if !filepath.IsAbs(req.Path) {
					return c.JSON(http.StatusBadRequest, Response{Message: "absolute server repository path required"})
				}
			}
			response := handler(c.Request().Context(), req)
			if !response.OK {
				return c.JSON(http.StatusBadRequest, response)
			}
			return c.JSON(http.StatusOK, response)
		})
	}
	return e
}

func Serve(ctx context.Context, handler Handler) error {
	lockPath, _, err := Paths()
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another Gitform agent owns the lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	config, err := tlsConfig(true)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(env("GITFORM_HOST", "0.0.0.0"), env("GITFORM_PORT", "8443"))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler: router(handler),
		TLSConfig: config,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second,
		WriteTimeout: 40 * time.Second,
		IdleTimeout: 60 * time.Second,
	}
	done := make(chan error, 1)
	go func() {
		done <- server.ServeTLS(listener, "", "")
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		err := server.Shutdown(shutdownCtx)
		if err != nil {
			_ = server.Close()
		}
		serveErr := <-done
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		return errors.Join(err, serveErr)
	}
}
