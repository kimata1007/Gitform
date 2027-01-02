package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/domain"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func TestNewAppKeyFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.pem")
	if _, err := NewApp(1, 2, file); err == nil {
		t.Fatal("accepted missing key file")
	}
	for _, key := range [][]byte{[]byte("invalid PEM"), testKey(t)} {
		if err := os.WriteFile(file, key, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := NewApp(1, 2, file)
		if (err != nil) != (string(key) == "invalid PEM") {
			t.Fatalf("NewApp error = %v", err)
		}
	}
}

func TestAppSharesTokenAcrossConcurrentRESTGraphQLAndGit(t *testing.T) {
	var issues atomic.Int32
	key := testKey(t)
	app, err := newApp(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/app/installations/2/access_tokens":
			if r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				t.Error("expected App JWT on token request")
			}
			issues.Add(1)
			return mockResponse(r, 201, nil, map[string]any{"token": "synthetic-token", "expires_at": time.Now().Add(time.Hour)}), nil
		case "/repos/acme/repo", "/graphql":
			if r.Header.Get("Authorization") != "token synthetic-token" {
				t.Error("expected installation token on API request")
			}
			return mockResponse(r, 200, nil, map[string]any{"id": 42}), nil
		default:
			return nil, errors.New("unexpected API request")
		}
	}), 1, 2, key)
	if err != nil {
		t.Fatal(err)
	}
	if issues.Load() != 0 {
		t.Fatal("initialization issued a token")
	}
	client := app.Client()
	ctx := context.Background()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			token, err := app.Token(ctx)
			if err != nil || token != "synthetic-token" {
				t.Errorf("unexpected token result: %v", err)
			}
		})
		wg.Go(func() {
			id, err := client.RepositoryID(ctx, "git@github.com:acme/repo")
			if err != nil {
				t.Error(err)
				return
			}
			if err := client.SetDraft(ctx, id, domain.PullRequestRecord{ID: "PR_1"}, true); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if issues.Load() != 1 {
		t.Fatalf("issued %d tokens, want 1", issues.Load())
	}
}

func TestAppRenewsExpiringTokenOnDemand(t *testing.T) {
	issues := 0
	app, err := newApp(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		issues++
		lifetime, token := 30*time.Second, "expiring-token"
		if issues > 1 {
			lifetime, token = time.Hour, "renewed-token"
		}
		return mockResponse(r, 201, nil, map[string]any{"token": token, "expires_at": time.Now().Add(lifetime)}), nil
	}), 1, 2, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"expiring-token", "renewed-token", "renewed-token"} {
		token, err := app.Token(context.Background())
		if err != nil || token != want {
			t.Fatalf("unexpected token result: %v", err)
		}
	}
	if issues != 2 {
		t.Fatalf("issued %d tokens, want 2", issues)
	}
}

func TestAppRejectsUntrustedDestinationsAndDoesNotReplay(t *testing.T) {
	key := testKey(t)
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			requests := 0
			app, err := newApp(roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				switch {
				case r.URL.Host != "api.github.com":
					t.Errorf("unexpected host %q", r.URL.Host)
				case requests == 1 && r.URL.Path == "/app/installations/2/access_tokens":
					return mockResponse(r, 201, nil, map[string]any{"token": "synthetic-token", "expires_at": time.Now().Add(time.Hour)}), nil
				case requests == 2 && r.URL.Path == "/repos/acme/repo":
					return mockResponse(r, 200, nil, map[string]int{"id": 42}), nil
				case requests == 3 && r.Method == "POST" && r.URL.Path == "/repos/acme/repo/pulls":
					header := http.Header{"Location": {"https://elsewhere.invalid/pulls"}}
					return mockResponse(r, status, header, map[string]string{"message": "secret echoed from server"}), nil
				default:
					t.Error("unexpected or repeated API request")
				}
				return nil, errors.New("unexpected request")
			}), 1, 2, key)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			client := app.Client()
			if _, err := client.RepositoryID(ctx, "https://elsewhere.invalid/acme/repo"); err == nil {
				t.Fatal("accepted untrusted remote")
			}
			id, err := client.RepositoryID(ctx, "https://github.com/acme/repo")
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.CreatePullRequest(ctx, id, "feature", "main", "title", "body", false)
			var statusErr apiStatusError
			if !errors.As(err, &statusErr) || statusErr.status != status || strings.Contains(err.Error(), "secret") {
				t.Fatalf("unexpected mutation error: %v", err)
			}
			if requests != 3 {
				t.Fatalf("requested %d times, want 3", requests)
			}
		})
	}
}

func TestAppIssuanceFailureAndCancellation(t *testing.T) {
	key := testKey(t)
	app, err := newApp(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/app/installations/2/access_tokens" {
			t.Errorf("API operation continued after token failure: %s", r.URL.Path)
		}
		header := http.Header{"Location": {"https://elsewhere.invalid/token"}}
		return mockResponse(r, http.StatusTemporaryRedirect, header, "synthetic secret"), nil
	}), 1, 2, key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.Client().RepositoryID(context.Background(), "https://github.com/acme/repo")
	var statusErr apiStatusError
	if !errors.As(err, &statusErr) || statusErr.status != 307 {
		t.Fatalf("expected token issuance failure, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := app.Token(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled token lookup, got %v", err)
	}
}

func TestAppCancelsTokenHTTPRequest(t *testing.T) {
	started := make(chan struct{})
	app, err := newApp(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, r.Context().Err()
	}), 1, 2, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := app.Token(ctx)
		result <- err
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("token request did not start")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not stop")
	}
}

func TestAppDefersRateLimitedRequestsAcrossClients(t *testing.T) {
	var apiCalls atomic.Int32
	app, err := newApp(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/app/installations/2/access_tokens" {
			return mockResponse(r, http.StatusCreated, nil, map[string]any{"token": "synthetic-token", "expires_at": time.Now().Add(time.Hour)}), nil
		}
		apiCalls.Add(1)
		header := http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)}}
		return mockResponse(r, http.StatusForbidden, header, map[string]string{"message": "secret"}), nil
	}), 1, 2, testKey(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.Client().RepositoryID(context.Background(), "https://github.com/acme/repo")
	var statusErr apiStatusError
	if !errors.As(err, &statusErr) || statusErr.status != http.StatusForbidden {
		t.Fatalf("first request: %v", err)
	}
	_, err = app.Client().RepositoryID(context.Background(), "https://github.com/acme/other")
	var limit rateLimitError
	if !errors.As(err, &limit) || apiCalls.Load() != 1 || strings.Contains(err.Error(), "secret") {
		t.Fatalf("deferred request: error=%v calls=%d", err, apiCalls.Load())
	}
}
