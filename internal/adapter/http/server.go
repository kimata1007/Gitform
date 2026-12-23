package http

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/config"
)

type Handler func(context.Context, api.Request) api.Response

func router(handler Handler) *echo.Echo {
	return actionRouter(handler, []string{"ping", "stop", "register", "unregister", "validate", "status", "events", "logs"})
}

func controllerRouter(handler Handler) *echo.Echo {
	return actionRouter(handler, []string{"check", "base", "apply", "remote-view"})
}

func actionRouter(handler Handler, actions []string) *echo.Echo {
	e := echo.New()
	e.GET("/health", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, api.Response{OK: true})
	})
	for _, action := range actions {
		e.POST("/api/v1/"+action, func(c *echo.Context) error {
			var req api.Request
			limit := int64(1 << 20)
			if action == "apply" {
				limit += 4 * ((api.MaxPackSize + 2) / 3)
			}
			reader := http.MaxBytesReader(c.Response(), c.Request().Body, limit)
			decoder := json.NewDecoder(reader)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&req); err != nil {
				return c.JSON(http.StatusBadRequest, api.Response{Message: "invalid request"})
			}
			if err := decoder.Decode(new(any)); err != io.EOF {
				return c.JSON(http.StatusBadRequest, api.Response{Message: "invalid request"})
			}
			req.Action = action
			switch action {
			case "register", "unregister", "validate", "status", "events":
				if !filepath.IsAbs(req.Path) {
					return c.JSON(http.StatusBadRequest, api.Response{Message: "absolute server repository path required"})
				}
			}
			response := handler(c.Request().Context(), req)
			if response.OK {
				switch action {
				case "events":
					response = fitEventPage(response, 0)
				case "remote-view":
					response = fitEventPage(response, 1)
				}
			}
			if !response.OK {
				return c.JSON(http.StatusBadRequest, response)
			}
			return c.JSON(http.StatusOK, response)
		})
	}
	return e
}

// fitEventPage counts the JSON-encoded strings, including their escaping. The
// optional status prefix must fit together with at least one pending event.
func fitEventPage(response api.Response, prefix int) api.Response {
	envelope := response
	envelope.More = true
	envelope.Lines = nil
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return api.Response{Message: err.Error()}
	}
	// Reserve space for the lines array keys and brackets, and the final LF.
	size := len(encoded) + len(`,"lines":[]`) + 1
	for i, line := range response.Lines {
		encoded, err := json.Marshal(line)
		if err != nil {
			return api.Response{Message: err.Error()}
		}
		size += len(encoded) + 1
		if size <= api.MaxResponseSize {
			continue
		}
		if i <= prefix {
			return api.Response{Message: "event page cannot fit a status or event in the response limit"}
		}
		response.More = true
		response.Lines = response.Lines[:i]
		break
	}
	return response
}

func Serve(ctx context.Context, handler Handler) error {
	lockPath, _, err := config.Paths()
	if err != nil {
		return err
	}
	tlsConfig, err := config.TLSConfig(true)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(config.Env("GITFORM_HOST", "127.0.0.1"), config.Env("GITFORM_PORT", "8443"))
	return serve(ctx, lockPath, address, tlsConfig, router(handler))
}

func ServeController(ctx context.Context, lockPath string, handler Handler) error {
	tlsConfig, err := config.ControllerTLSConfig(true)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(config.Env("GITFORM_CONTROLLER_HOST", "127.0.0.1"), config.Env("GITFORM_CONTROLLER_PORT", "8444"))
	return serve(ctx, lockPath, address, tlsConfig, controllerRouter(handler))
}

func serve(ctx context.Context, lockPath, address string, tlsConfig *tls.Config, handler http.Handler) error {
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another Gitform agent owns the lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      95 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan error, 1)
	go func() {
		done <- server.ServeTLS(listener, "", "")
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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
