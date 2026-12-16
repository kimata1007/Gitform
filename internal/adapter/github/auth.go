package github

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"sync"
)

// authTransport obtains credentials on demand. Never replay a failed mutation.
type authTransport struct {
	base   http.RoundTripper
	token  func(context.Context, string) (string, error)
	mu     sync.Mutex
	states map[string]string
}

func (a *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Hostname()
	if host == "api.github.com" {
		host = "github.com"
	}
	if req.URL.Scheme != "https" {
		return nil, errors.New("GitHub authentication requires HTTPS")
	}
	token, err := a.token(req.Context(), host)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		a.setState(host, "authentication required")
		return nil, errors.New("GitHub authentication unavailable; run gh auth login")
	}
	copy := req.Clone(req.Context())
	copy.Header.Set("Authorization", "Bearer "+token)
	response, err := a.base.RoundTrip(copy)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized {
		a.setState(host, "authentication required")
	} else if response.StatusCode >= 200 && response.StatusCode < 300 {
		a.setState(host, "authenticated")
	}
	return response, nil
}

func (a *authTransport) setState(host, state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	previous := a.states[host]
	if previous == state {
		return
	}
	a.states[host] = state
	if state == "authentication required" {
		slog.Warn("GitHub authentication required; run gh auth login", "host", host)
	} else if previous == "authentication required" {
		slog.Info("GitHub authentication restored", "host", host)
	}
}

func (c *Client) AuthenticationStatus() []string {
	if c.auth == nil {
		return nil
	}
	c.auth.mu.Lock()
	defer c.auth.mu.Unlock()
	lines := make([]string, 0, len(c.auth.states))
	for host, state := range c.auth.states {
		lines = append(lines, "GitHub "+host+": "+state)
	}
	sort.Strings(lines)
	return lines
}
