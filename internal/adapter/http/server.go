package http

import (
	"context"
	"crypto/subtle"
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

	"github.com/kimata1007/gitform/internal/adapter/controllerauth"
	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/config"
)

type Handler func(context.Context, api.Request) api.Response

func router(handler Handler) *echo.Echo {
	return actionRouter(handler, []string{"ping", "stop", "register", "unregister", "validate", "status", "events", "logs"}, nil)
}

func localAgentRouter(handler Handler, token string) http.Handler {
	routes := router(handler)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		presented := config.BearerToken(req.Header.Values("Authorization"))
		if subtle.ConstantTimeCompare([]byte(presented), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "local agent authentication failed", http.StatusUnauthorized)
			return
		}
		routes.ServeHTTP(w, req)
	})
}

func controllerRouter(handler Handler, tokens controllerauth.PolicyFile) *echo.Echo {
	return actionRouter(handler, []string{"check", "base", "apply", "remote-view"}, tokens.Authenticate)
}

func actionRouter(handler Handler, actions []string, authenticate func(string) (controllerauth.Record, error)) *echo.Echo {
	e := echo.New()
	e.GET("/health", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, api.Response{OK: true})
	})
	for _, action := range actions {
		e.POST("/api/v1/"+action, func(c *echo.Context) error {
			var identity controllerauth.Record
			if authenticate != nil {
				var err error
				identity, err = authenticate(config.BearerToken(c.Request().Header.Values("Authorization")))
				if err != nil {
					c.Response().Header().Set("WWW-Authenticate", "Bearer")
					return c.JSON(http.StatusUnauthorized, api.Response{Message: "controller authentication failed"})
				}
			}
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
			if authenticate != nil && !identity.Allows(req.Repository) {
				return c.JSON(http.StatusForbidden, api.Response{Message: "repository access denied"})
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
	host := config.Env("GITFORM_HOST", "127.0.0.1")
	if !config.IsLoopback(host) {
		return errors.New("local agent must bind to a loopback IP")
	}
	token, err := config.LocalAgentToken(true)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(host, config.Env("GITFORM_PORT", "8443"))
	return serve(ctx, lockPath, address, nil, localAgentRouter(handler, token))
}

func ServeController(ctx context.Context, lockPath string, handler Handler) error {
	host := config.Env("GITFORM_CONTROLLER_HOST", "127.0.0.1")
	address := net.JoinHostPort(host, config.Env("GITFORM_CONTROLLER_PORT", "8444"))
	var tlsConfig *tls.Config
	switch config.Env("GITFORM_CONTROLLER_TRANSPORT", "local") {
	case "local":
		if !config.IsLoopback(host) {
			return errors.New("local controller must bind to a loopback IP")
		}
	case "proxy":
		// The operator must restrict backend access to the trusted HTTPS proxy.
	case "tls":
		var err error
		tlsConfig, err = config.ControllerTLSConfig(true)
		if err != nil {
			return err
		}
	default:
		return errors.New("controller transport must be local, proxy, or tls")
	}
	authFile, err := config.ControllerAuthFile()
	if err != nil {
		return err
	}
	tokens := controllerauth.PolicyFile(authFile)
	if _, err := tokens.Load(); err != nil {
		return err
	}
	return serve(ctx, lockPath, address, tlsConfig, controllerRouter(handler, tokens))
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
		if tlsConfig == nil {
			done <- server.Serve(listener)
			return
		}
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
