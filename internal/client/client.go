package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kimata1007/gitform/internal/api"
	"github.com/kimata1007/gitform/internal/config"
)

func Send(ctx context.Context, req api.Request) (api.Response, error) {
	tlsConfig, err := config.TLSConfig(false)
	if err != nil {
		return api.Response{}, err
	}
	base, err := url.Parse(config.Env("GITFORM_API_URL", "https://localhost:"+config.Env("GITFORM_PORT", "8443")))
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return api.Response{}, errors.New("GITFORM_API_URL must be an HTTPS URL")
	}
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
	transport := &http.Transport{TLSClientConfig: tlsConfig}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       35 * time.Second,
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
	if err := json.NewDecoder(io.LimitReader(result.Body, 1<<20)).Decode(&response); err != nil {
		return response, err
	}
	if result.StatusCode != http.StatusOK || !response.OK {
		return response, fmt.Errorf("API status %d: %s", result.StatusCode, response.Message)
	}
	return response, nil
}
