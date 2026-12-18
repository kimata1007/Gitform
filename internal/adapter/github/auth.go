package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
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
	installation, err := ghinstallation.New(apiTransport{base}, appID, installationID, key)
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
