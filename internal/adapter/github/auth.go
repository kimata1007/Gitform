package github

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
)

// authTransport obtains credentials on demand. Never replay a failed mutation.
type authTransport struct {
	base  http.RoundTripper
	token func(context.Context, string) (string, error)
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
		slog.Warn("GitHub authentication required; run gh auth login", "host", host)
		return nil, errors.New("GitHub authentication unavailable; run gh auth login")
	}
	copy := req.Clone(req.Context())
	copy.Header.Set("Authorization", "Bearer "+token)
	response, err := a.base.RoundTrip(copy)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized {
		slog.Warn("GitHub authentication required; run gh auth login", "host", host)
	}
	return response, nil
}
