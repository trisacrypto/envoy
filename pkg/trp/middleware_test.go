package trp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/config"
	"github.com/trisacrypto/envoy/pkg/web/api/v1"
	"github.com/trisacrypto/trisa/pkg/openvasp"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestAPICheck(t *testing.T) {
	tests := []struct {
		name           string
		versionHeader  string
		extHeader      string
		wantStatus     int
		wantNextCalled bool
		wantVersionCtx string
		wantExtCtx     string
	}{
		{
			name:           "Missing API version header is rejected",
			versionHeader:  "",
			wantStatus:     http.StatusBadRequest,
			wantNextCalled: false,
		},
		{
			name:           "Version below supported range is rejected",
			versionHeader:  "2.0.9",
			wantStatus:     http.StatusBadRequest,
			wantNextCalled: false,
		},
		{
			name:           "Version at upper bound 3.2.0 is rejected",
			versionHeader:  "3.2.0",
			wantStatus:     http.StatusBadRequest,
			wantNextCalled: false,
		},
		{
			name:           "Minimum supported version 2.1.0 is accepted",
			versionHeader:  "2.1.0",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
			wantVersionCtx: "2.1.0",
		},
		{
			name:           "Valid version 3.1.0 with extensions is accepted",
			versionHeader:  "3.1.0",
			extHeader:      "extended-ivms101, sealed-trisa-envelope",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
			wantVersionCtx: "3.1.0",
			wantExtCtx:     "extended-ivms101, sealed-trisa-envelope",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nextCalled := false
			var gotVersion, gotExt string

			router := gin.New()
			router.GET("/test", APICheck, func(c *gin.Context) {
				nextCalled = true
				if v, ok := c.Get(ctxAPIVersionKey); ok {
					gotVersion = v.(string)
				}
				if e, ok := c.Get(ctxExtensionsKey); ok {
					gotExt = e.(string)
				}
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			if tc.versionHeader != "" {
				req.Header.Set(openvasp.APIVersionHeader, tc.versionHeader)
			}
			if tc.extHeader != "" {
				req.Header.Set(openvasp.APIExtensionsHeader, tc.extHeader)
			}

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, tc.wantStatus, rec.Code, "unexpected HTTP status code from APICheck")
			require.Equal(t, tc.wantNextCalled, nextCalled, "unexpected next handler execution state")

			if tc.wantNextCalled {
				require.Equal(t, openvasp.APIVersion, rec.Header().Get(openvasp.APIVersionHeader), "expected server API version header in response")
				require.Equal(t, tc.wantVersionCtx, gotVersion, "expected request API version stored in gin context")
				require.Equal(t, tc.wantExtCtx, gotExt, "expected API extensions stored in gin context")
			}
		})
	}
}

func TestVerifyTRPCore(t *testing.T) {
	tests := []struct {
		name           string
		method         string
		reqID          string
		contentType    string
		wantStatus     int
		wantNextCalled bool
	}{
		{
			name:           "Non-POST method returns 405 Method Not Allowed",
			method:         http.MethodGet,
			reqID:          "11111111-1111-1111-1111-111111111111",
			contentType:    openvasp.MIMEJSON,
			wantStatus:     http.StatusMethodNotAllowed,
			wantNextCalled: false,
		},
		{
			name:           "Missing request identifier returns 400 Bad Request",
			method:         http.MethodPost,
			reqID:          "",
			contentType:    openvasp.MIMEJSON,
			wantStatus:     http.StatusBadRequest,
			wantNextCalled: false,
		},
		{
			name:           "Malformed content-type returns 415 Unsupported Media Type",
			method:         http.MethodPost,
			reqID:          "11111111-1111-1111-1111-111111111111",
			contentType:    "application/json; charset=",
			wantStatus:     http.StatusUnsupportedMediaType,
			wantNextCalled: false,
		},
		{
			name:           "Non-JSON content-type returns 415 Unsupported Media Type",
			method:         http.MethodPost,
			reqID:          "11111111-1111-1111-1111-111111111111",
			contentType:    "text/plain",
			wantStatus:     http.StatusUnsupportedMediaType,
			wantNextCalled: false,
		},
		{
			name:           "Valid POST with JSON content-type and charset succeeds",
			method:         http.MethodPost,
			reqID:          "11111111-1111-1111-1111-111111111111",
			contentType:    "application/json; charset=utf-8",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
		{
			name:           "Valid POST with omitted content-type defaults to JSON and succeeds",
			method:         http.MethodPost,
			reqID:          "22222222-2222-2222-2222-222222222222",
			contentType:    "",
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nextCalled := false
			var gotID string

			router := gin.New()
			router.Any("/transfers", VerifyTRPCore, func(c *gin.Context) {
				nextCalled = true
				if v, ok := c.Get(ctxIdentifierKey); ok {
					gotID = v.(string)
				}
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(tc.method, "/transfers", nil)
			if tc.reqID != "" {
				req.Header.Set(openvasp.RequestIdentifierHeader, tc.reqID)
			}
			if tc.contentType != "" {
				req.Header.Set(openvasp.ContentTypeHeader, tc.contentType)
			}

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.Equal(t, tc.wantStatus, rec.Code, "unexpected HTTP status code from VerifyTRPCore")
			require.Equal(t, tc.wantNextCalled, nextCalled, "unexpected next handler execution state")

			if tc.wantNextCalled {
				require.Equal(t, tc.reqID, rec.Header().Get(openvasp.RequestIdentifierHeader), "expected request identifier echoed in response header")
				require.Equal(t, tc.reqID, gotID, "expected request identifier stored in gin context")
			}
		})
	}
}

func TestTRPInfo(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/transfers/a/acct-123?t=i", nil)
	c.Set(ctxAPIVersionKey, "3.1.0")
	c.Set(ctxIdentifierKey, "33333333-3333-3333-3333-333333333333")
	c.Set(ctxExtensionsKey, " extended-ivms101 , sealed-trisa-envelope ")

	info := TRPInfo(c)
	require.Equal(t, "/transfers/a/acct-123?t=i", info.Address, "expected request URL to be captured in TRPInfo")
	require.Equal(t, "3.1.0", info.APIVersion, "expected API version from context")
	require.Equal(t, "33333333-3333-3333-3333-333333333333", info.RequestIdentifier, "expected request identifier from context")
	require.Equal(t, []string{"extended-ivms101", "sealed-trisa-envelope"}, info.APIExtensions, "expected extensions to be split and trimmed")
}

func TestMaintenanceMiddleware(t *testing.T) {
	t.Run("Disabled returns nil middleware", func(t *testing.T) {
		srv := &Server{conf: config.Config{Maintenance: false}}
		require.Nil(t, srv.Maintenance(), "expected nil middleware when maintenance mode is disabled")
	})

	t.Run("Enabled aborts with 503 and maintenance status payload", func(t *testing.T) {
		srv := &Server{
			conf:    config.Config{Maintenance: true},
			started: time.Now().Add(-5 * time.Second),
		}

		nextCalled := false
		router := gin.New()
		router.Use(srv.Maintenance())
		router.GET("/version", func(c *gin.Context) {
			nextCalled = true
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/version", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		require.False(t, nextCalled, "expected maintenance middleware to abort before handler")
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "expected 503 Service Unavailable in maintenance mode")

		var reply api.StatusReply
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply), "expected valid JSON StatusReply body")
		require.Equal(t, serverStatusMaintenance, reply.Status, "expected maintenance status string")
	})
}
