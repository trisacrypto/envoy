package trp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/web/api/v1"
)

func TestStatusAndProbes(t *testing.T) {
	tests := []struct {
		name           string
		healthy        bool
		ready          bool
		wantStatusText string
		wantHealthCode int
		wantHealthBody string
		wantReadyCode  int
		wantReadyBody  string
	}{
		{
			name:           "Healthy and ready",
			healthy:        true,
			ready:          true,
			wantStatusText: serverStatusOK,
			wantHealthCode: http.StatusOK,
			wantHealthBody: serverStatusOK,
			wantReadyCode:  http.StatusOK,
			wantReadyBody:  serverStatusOK,
		},
		{
			name:           "Healthy but not ready",
			healthy:        true,
			ready:          false,
			wantStatusText: serverStatusNotReady,
			wantHealthCode: http.StatusOK,
			wantHealthBody: serverStatusOK,
			wantReadyCode:  http.StatusServiceUnavailable,
			wantReadyBody:  serverStatusNotReady,
		},
		{
			name:           "Unhealthy",
			healthy:        false,
			ready:          false,
			wantStatusText: serverStatusUnhealthy,
			wantHealthCode: http.StatusServiceUnavailable,
			wantHealthBody: serverStatusUnhealthy,
			wantReadyCode:  http.StatusServiceUnavailable,
			wantReadyBody:  serverStatusNotReady,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := &Server{started: time.Now().Add(-2 * time.Second)}
			srv.SetStatus(tc.healthy, tc.ready)

			router := gin.New()
			router.GET("/status", srv.Status)
			router.GET("/healthz", srv.Healthz)
			router.GET("/readyz", srv.Readyz)

			// /status
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
			require.Equal(t, http.StatusOK, rec.Code, "expected 200 OK from /status")
			var reply api.StatusReply
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply), "expected valid JSON StatusReply")
			require.Equal(t, tc.wantStatusText, reply.Status, "unexpected status string from /status")

			// /healthz
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			require.Equal(t, tc.wantHealthCode, rec.Code, "unexpected status code from /healthz")
			require.Equal(t, tc.wantHealthBody, rec.Body.String(), "unexpected body from /healthz")

			// /readyz
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			require.Equal(t, tc.wantReadyCode, rec.Code, "unexpected status code from /readyz")
			require.Equal(t, tc.wantReadyBody, rec.Body.String(), "unexpected body from /readyz")
		})
	}
}

func TestNotFoundAndNotAllowed(t *testing.T) {
	srv := &Server{}
	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.NoRoute(srv.NotFound)
	router.NoMethod(srv.NotAllowed)
	router.POST("/only-post", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	t.Run("Unknown route returns 404 JSON", func(t *testing.T) {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
		require.Equal(t, http.StatusNotFound, rec.Code, "expected 404 Not Found for unknown route")
	})

	t.Run("Wrong method returns 405 JSON", func(t *testing.T) {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/only-post", nil))
		require.Equal(t, http.StatusMethodNotAllowed, rec.Code, "expected 405 Method Not Allowed for unsupported method")
	})
}
