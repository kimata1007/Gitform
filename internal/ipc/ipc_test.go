package ipc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRouter(t *testing.T) {
	e := router(func(_ context.Context, req Request) Response {
		return Response{OK: true, Message: req.Action}
	})
	for _, tc := range []struct {
		path string
		body string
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

func TestTLSRequiresCredentials(t *testing.T) {
	t.Setenv("GITFORM_TLS_CERT_FILE", "")
	t.Setenv("GITFORM_TLS_KEY_FILE", "")
	if _, err := tlsConfig(true); err == nil {
		t.Fatal("missing server credentials accepted")
	}
}
