package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/config"
)

func Send(ctx context.Context, req api.Request) (api.Response, error) {
	token, err := config.LocalAgentToken(false)
	if err != nil {
		return api.Response{}, err
	}
	address := net.JoinHostPort(config.Env("GITFORM_HOST", "127.0.0.1"), config.Env("GITFORM_PORT", "8443"))
	endpoint := config.Env("GITFORM_API_URL", "http://"+address)
	parsed, err := apiEndpoint(endpoint)
	if err != nil || parsed.Scheme != "http" || !config.IsLoopback(parsed.Hostname()) {
		return api.Response{}, errors.New("local agent endpoint must be an HTTP URL with a loopback IP")
	}
	return send(ctx, req, nil, parsed, 35*time.Second, token)
}

func apiEndpoint(endpoint string) (*url.URL, error) {
	base, err := url.Parse(endpoint)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		(base.Scheme != "https" && (base.Scheme != "http" || !config.IsLoopback(base.Hostname()))) {
		return nil, errors.New("API endpoint must use HTTPS or HTTP with a loopback IP")
	}
	return base, nil
}

func send(ctx context.Context, req api.Request, tlsConfig *tls.Config, base *url.URL, timeout time.Duration, token string) (api.Response, error) {
	var err error
	if req.Path == "." {
		req.Path, err = os.Getwd()
		if err != nil {
			return api.Response{}, err
		}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return api.Response{}, err
	}
	endpoint := strings.TrimRight(base.String(), "/") + "/api/v1/" + url.PathEscape(req.Action)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return api.Response{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	transport := &http.Transport{TLSClientConfig: tlsConfig}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	result, err := client.Do(request)
	if err != nil {
		return api.Response{}, err
	}
	defer func() { _ = result.Body.Close() }()
	var response api.Response
	if err := json.NewDecoder(io.LimitReader(result.Body, api.MaxResponseSize)).Decode(&response); err != nil {
		return response, err
	}
	if result.StatusCode != http.StatusOK || !response.OK {
		return response, fmt.Errorf("API status %d: %s", result.StatusCode, response.Message)
	}
	return response, nil
}
