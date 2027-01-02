package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
)

// App shares ghinstallation's in-memory installation token between REST,
// GraphQL and Git. Constructing it only validates local credentials.
type App struct {
	installation *ghinstallation.Transport
}

func NewApp(appID, installationID int64, keyFile string) (*App, error) {
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, errors.New("cannot read GitHub App private key file")
	}
	return newApp(http.DefaultTransport, appID, installationID, key)
}

func newApp(base http.RoundTripper, appID, installationID int64, key []byte) (*App, error) {
	if appID <= 0 || installationID <= 0 {
		return nil, errors.New("GitHub App and installation IDs must be positive")
	}
	limit := &rateLimitTransport{base: base}
	installation, err := ghinstallation.New(apiTransport{limit}, appID, installationID, key)
	if err != nil {
		return nil, errors.New("invalid GitHub App RSA private key")
	}
	return &App{installation: installation}, nil
}

func (a *App) Client() *Client {
	return New(&http.Client{
		Transport: apiTransport{a.installation},
		Timeout:   30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	})
}

func (a *App) Token(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	token, err := a.installation.Token(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		return "", fmt.Errorf("obtain GitHub App installation token: %w", safeTransportError(err))
	}
	if token == "" {
		return "", errors.New("GitHub App returned an empty installation token")
	}
	return token, nil
}

// rateLimitTransport defers API requests across repositories without holding a
// caller or repository lock until the reset time. The next reconciliation retries.
type rateLimitTransport struct {
	base  http.RoundTripper
	mu    sync.Mutex
	reset time.Time
}

func (t *rateLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	reset := t.reset
	t.mu.Unlock()
	if time.Now().Before(reset) {
		closeRequest(req)
		return nil, rateLimitError{reset: reset}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		seconds, parseErr := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64)
		if parseErr == nil {
			until := time.Unix(seconds, 0)
			t.mu.Lock()
			if until.After(t.reset) {
				t.reset = until
			}
			t.mu.Unlock()
		}
	}
	return resp, nil
}

type rateLimitError struct{ reset time.Time }

func (e rateLimitError) Error() string {
	return fmt.Sprintf("GitHub API rate limit exhausted until %s", e.reset.UTC().Format(time.RFC3339))
}

// apiTransport checks the destination both before token lookup and before
// credentials reach the network, including the App JWT used for token issuance.
type apiTransport struct {
	base http.RoundTripper
}

func (a apiTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != "api.github.com" || req.URL.User != nil ||
		(req.Host != "" && req.Host != "api.github.com") {
		closeRequest(req)
		return nil, errors.New("GitHub App authentication only supports https://api.github.com")
	}
	if err := req.Context().Err(); err != nil {
		closeRequest(req)
		return nil, err
	}
	if req.Header.Get("Authorization") == "token " {
		closeRequest(req)
		return nil, errors.New("GitHub App returned an empty installation token")
	}
	resp, err := a.base.RoundTrip(req)
	if err != nil {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, safeTransportError(err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, apiStatusError{method: req.Method, status: resp.StatusCode}
	}
	return resp, nil
}

func closeRequest(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

type apiStatusError struct {
	method string
	status int
}

func (e apiStatusError) Error() string {
	return fmt.Sprintf("GitHub API %s to api.github.com failed (HTTP %d)", e.method, e.status)
}

func safeTransportError(err error) error {
	var limit rateLimitError
	if errors.As(err, &limit) {
		return limit
	}
	var status apiStatusError
	if errors.As(err, &status) {
		return status
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return errors.New("GitHub API request failed at api.github.com")
}
