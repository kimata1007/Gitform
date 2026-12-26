package http

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/controllerauth"
	"github.com/kimata1007/gitform/internal/api"
)

func TestRouter(t *testing.T) {
	e := router(func(_ context.Context, req api.Request) api.Response {
		return api.Response{OK: true, Message: req.Action}
	})
	for _, tc := range []struct {
		path   string
		body   string
		status int
	}{
		{"/api/v1/ping", "{}", http.StatusOK},
		{"/api/v1/register", `{"path":"."}`, http.StatusBadRequest},
		{"/api/v1/register", `{"path":"/repos/example"}`, http.StatusOK},
		{"/api/v1/ping", "{", http.StatusBadRequest},
		{"/api/v1/unknown", "{}", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		e.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("%s: got %d, want %d", tc.path, rec.Code, tc.status)
		}
	}
}

func TestControllerOnlyAcceptsRemoteRoutes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	token := strings.Repeat("a", 64)
	writePolicy := func(expires time.Time) {
		t.Helper()
		data := fmt.Sprintf(`[{"sha256":"%x","expires_at":%q,"repositories":["example/test"]}]`,
			sha256.Sum256([]byte(token)), expires.UTC().Format(time.RFC3339))
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writePolicy(time.Now().Add(time.Hour))
	e := controllerRouter(func(_ context.Context, req api.Request) api.Response {
		return api.Response{OK: true, Message: req.Repository}
	}, controllerauth.PolicyFile(path))
	for _, tc := range []struct {
		action string
		body   string
		auth   string
		want   int
	}{
		{"check", `{"repository":"https://github.com/example/test.git"}`, token, http.StatusOK},
		{"check", `{"repository":"git@github.com:Example/Test.git"}`, token, http.StatusOK},
		{"check", `{"repository":"https://github.com/example/other.git"}`, token, http.StatusForbidden},
		{"check", `{"unknown":true}`, token, http.StatusBadRequest},
		{"apply", `{}{}`, token, http.StatusBadRequest},
		{"apply", `{}`, "", http.StatusUnauthorized},
		{"remote-view", `{}`, strings.Repeat("b", 64), http.StatusUnauthorized},
		{"register", `{"path":"/tmp/work"}`, token, http.StatusNotFound},
		{"stop", `{}`, token, http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+tc.action, strings.NewReader(tc.body))
		if tc.auth != "" {
			req.Header.Set("Authorization", "Bearer "+tc.auth)
		}
		e.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status=%d, want %d", tc.action, rec.Code, tc.want)
		}
	}
	for _, state := range []string{"expired", "revoked"} {
		t.Run(state, func(t *testing.T) {
			if state == "expired" {
				writePolicy(time.Now().Add(-time.Hour))
			} else if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/check", strings.NewReader(`{"repository":"https://github.com/example/test.git"}`))
			req.Header.Set("Authorization", "Bearer "+token)
			e.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status=%d, want 401", rec.Code)
			}
		})
	}
}

func TestEventPagesRespectResponseLimit(t *testing.T) {
	large := strings.Repeat("<", api.MaxResponseSize/8)
	for _, tc := range []struct {
		action string
		prefix []string
	}{
		{"events", nil},
		{"remote-view", []string{`{"plans":[]}`}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := actionRouter(func(context.Context, api.Request) api.Response {
				return api.Response{OK: true, Lines: append(append([]string{}, tc.prefix...), large, large)}
			}, []string{tc.action}, nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/"+tc.action, strings.NewReader(`{"path":"/repo"}`)))
			if rec.Code != http.StatusOK || rec.Body.Len() > api.MaxResponseSize {
				t.Fatalf("invalid response: status=%d bytes=%d", rec.Code, rec.Body.Len())
			}
			var page api.Response
			if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			if !page.More || len(page.Lines) != len(tc.prefix)+1 || page.Lines[len(tc.prefix)] != large {
				t.Fatalf("expected one full event and a continuation, got %d lines, more=%t", len(page.Lines), page.More)
			}
		})
	}
}

func TestLocalAgentRoutesRequireToken(t *testing.T) {
	token := strings.Repeat("a", 64)
	server := localAgentRouter(func(context.Context, api.Request) api.Response {
		return api.Response{OK: true}
	}, token)
	for _, tc := range []struct {
		header string
		status int
	}{
		{"", http.StatusUnauthorized},
		{"Bearer " + strings.Repeat("b", 64), http.StatusUnauthorized},
		{"Bearer " + token, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/stop", strings.NewReader("{}"))
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("status=%d, want %d", rec.Code, tc.status)
		}
	}
}
