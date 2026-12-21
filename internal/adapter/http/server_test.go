package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	e := controllerRouter(func(_ context.Context, req api.Request) api.Response {
		return api.Response{OK: true, Message: req.Repository}
	})
	for _, tc := range []struct {
		action string
		body   string
		want   int
	}{
		{"check", `{"repository":"https://github.com/example/test.git"}`, http.StatusOK},
		{"check", `{"unknown":true}`, http.StatusBadRequest},
		{"apply", `{}{}`, http.StatusBadRequest},
		{"register", `{"path":"/tmp/work"}`, http.StatusNotFound},
		{"stop", `{}`, http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/"+tc.action, strings.NewReader(tc.body)))
		if rec.Code != tc.want {
			t.Errorf("%s: status=%d, want %d", tc.action, rec.Code, tc.want)
		}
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
			}, []string{tc.action})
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
