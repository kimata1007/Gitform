package github

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimitDefersRequestsUntilReset(t *testing.T) {
	var calls atomic.Int32
	reset := time.Now().Add(time.Hour).Unix()
	transport := &rateLimitTransport{base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		header := http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(reset, 10)}}
		return mockResponse(r, http.StatusForbidden, header, nil), nil
	})}
	request := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.github.com/repos/a/b", nil)
		if err != nil {
			t.Fatal(err)
		}
		return transport.RoundTrip(req)
	}
	resp, err := request()
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_, err = request()
	var limit rateLimitError
	if !errors.As(err, &limit) || limit.reset.Unix() != reset || calls.Load() != 1 {
		t.Fatalf("deferred request: error=%v calls=%d", err, calls.Load())
	}
	transport.mu.Lock()
	transport.reset = time.Now().Add(-time.Second)
	transport.mu.Unlock()
	resp, err = request()
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if calls.Load() != 2 {
		t.Fatalf("requests after reset = %d, want 2", calls.Load())
	}
}

func TestRateLimitIgnoresInvalidReset(t *testing.T) {
	var calls int
	transport := &rateLimitTransport{base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return mockResponse(r, http.StatusForbidden, http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"invalid"}}, nil), nil
	})}
	for range 2 {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://api.github.com/", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if calls != 2 {
		t.Fatalf("requests = %d, want 2", calls)
	}
}
