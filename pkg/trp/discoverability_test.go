package trp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/trisa/pkg/openvasp"
	"github.com/trisacrypto/trisa/pkg/openvasp/extensions/discoverability"
)

func TestDiscoverabilityEndpoints(t *testing.T) {
	srv := &Server{
		started: time.Now().Add(-10 * time.Second),
		healthy: true,
		ready:   true,
	}
	srv.initializeDiscoverability()

	router := gin.New()
	router.GET("/version", srv.TRPVersion)
	router.GET("/extensions", srv.TRPExtensions)
	router.GET("/uptime", srv.Uptime)

	t.Run("TRPVersion returns API version and vendor", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/version", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, "expected 200 OK from /version")

		var out discoverability.Version
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "expected valid JSON version payload")
		require.Equal(t, openvasp.APIVersion, out.Version, "expected configured OpenVASP API version")
		require.Equal(t, vendor, out.Vendor, "expected TRISA Envoy vendor name")
	})

	t.Run("TRPExtensions returns required and supported extensions", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/extensions", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, "expected 200 OK from /extensions")

		var out discoverability.Extensions
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "expected valid JSON extensions payload")
		require.Equal(t, []string{extExtendedIVMS}, out.Required, "expected extended-ivms101 as required extension")
		require.Equal(t, []string{extSealedEnvelope, extUnsealedEnvelope}, out.Supported, "expected sealed and unsealed envelope extensions")
	})

	t.Run("Uptime returns plain text seconds when healthy and ready", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/uptime", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, "expected 200 OK from /uptime when healthy and ready")
		require.Equal(t, openvasp.MIMEPlainText, rec.Header().Get("Content-Type"), "expected text/plain content type")

		secs, err := strconv.Atoi(rec.Body.String())
		require.NoError(t, err, "expected integer uptime seconds in response body")
		require.GreaterOrEqual(t, secs, 10, "expected uptime to reflect elapsed time since start")
	})

	t.Run("Uptime returns 503 when server is not ready or unhealthy", func(t *testing.T) {
		srv.SetStatus(true, false)
		req := httptest.NewRequest(http.MethodGet, "/uptime", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "expected 503 Service Unavailable when not ready")
	})
}
