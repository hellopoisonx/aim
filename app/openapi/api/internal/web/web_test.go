package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHandlerServesConsoleAssets(t *testing.T) {
	handler := Handler()

	cases := []struct {
		path        string
		contentType string
		contains    string
	}{
		{"/", "text/html", "AIM OpenAPI 控制台"},
		{"/index.html", "text/html", "app.js"},
		{"/app.js", "text/javascript", "API_BASE"},
		{"/styles.css", "text/css", ".shell"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, tc.path)
		require.Contains(t, rec.Header().Get("Content-Type"), tc.contentType, tc.path)
		require.Contains(t, rec.Body.String(), tc.contains, tc.path)
	}
}

func TestHandlerRejectsUnknownPathAndMethod(t *testing.T) {
	handler := Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/../go.mod", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}")))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Equal(t, "GET, HEAD", rec.Header().Get("Allow"))
}
