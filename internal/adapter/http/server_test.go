package http

import (
	"context"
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
