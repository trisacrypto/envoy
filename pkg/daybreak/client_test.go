package daybreak_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/config"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/hawk"
)

// Daybreak license credentials for tests; the secret is 32 random bytes encoded as
// base64 without padding, the format shown on the Daybreak license credentials page.
const (
	clientID     = "01JFB2Y5Z8M3Q4R6S7T9V0W1XA"
	clientSecret = "EXKlPTX0N6jYr+yNX7IbACxKNuBFhDexo0YkK5NU+Z0"
	otherID      = "01JFB2Y5Z8M3Q4R6S7T9V0W1XB"
)

var (
	secret, _   = base64.RawStdEncoding.DecodeString(clientSecret)
	otherSecret = make([]byte, 32)

	companyID = uuid.MustParse("6f1c2a8e-3d4b-4e5f-9a7b-1c2d3e4f5a6b")
	contactID = uuid.MustParse("0a9b8c7d-6e5f-4a3b-8c1d-2e3f4a5b6c7d")
	modified  = time.Date(2026, 12, 11, 15, 4, 5, 0, time.UTC)

	company = &daybreak.Company{
		ID:               companyID,
		LEI:              "5493001KJTIIGC8Y1R12",
		Domain:           "example.com",
		Name:             "Example VASP",
		Website:          "https://example.com",
		Country:          "US",
		BusinessCategory: "PRIVATE_ORGANIZATION",
		VASPCategories:   []string{"Exchange", "Custodian"},
		NumContacts:      1,
		IVMS101:          json.RawMessage(`{"name":{"nameIdentifiers":[{"legalPersonName":"Example VASP"}]}}`),
		VerifiedOn:       modified.Add(-24 * time.Hour),
		Created:          modified.Add(-48 * time.Hour),
		Modified:         modified,
	}

	contact = &daybreak.Contact{
		ID:        contactID,
		Name:      "Jane Doe",
		Email:     "compliance@example.com",
		Role:      "Compliance Officer",
		CompanyID: companyID,
		Created:   modified.Add(-48 * time.Hour),
		Modified:  modified,
	}
)

//===========================================================================
// Tests
//===========================================================================

func TestNewClient(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		_, err := daybreak.NewClient(validConfig("https://daybreaks.directory"))
		require.NoError(t, err, "expected a client to be created from a valid config")
	})

	t.Run("NotEnabled", func(t *testing.T) {
		conf := validConfig("https://daybreaks.directory")
		conf.Enabled = false

		_, err := daybreak.NewClient(conf)
		require.ErrorIs(t, err, daybreak.ErrNotEnabled, "expected no client to be created when daybreak is disabled")
	})

	// The config is validated so that bad credentials are reported up front.
	t.Run("InvalidConfig", func(t *testing.T) {
		tests := map[string]struct {
			mutate func(*config.DaybreakConfig)
			err    string
		}{
			"NoEndpoint":       {func(c *config.DaybreakConfig) { c.Endpoint = "" }, "daybreak.endpoint is required"},
			"EndpointNoScheme": {func(c *config.DaybreakConfig) { c.Endpoint = "daybreaks.directory" }, "daybreak.endpoint not a valid url"},
			"NoClientID":       {func(c *config.DaybreakConfig) { c.ClientID = "" }, "daybreak.client_id is required"},
			"ClientIDNotULID":  {func(c *config.DaybreakConfig) { c.ClientID = "1234567890" }, "daybreak.client_id must be a ulid"},
			"NoClientSecret":   {func(c *config.DaybreakConfig) { c.ClientSecret = "" }, "daybreak.client_secret is required"},
			"PaddedSecret":     {func(c *config.DaybreakConfig) { c.ClientSecret += "=" }, "daybreak.client_secret must be at least 32 bytes"},
			"ShortSecret":      {func(c *config.DaybreakConfig) { c.ClientSecret = clientSecret[:40] }, "daybreak.client_secret must be at least 32 bytes"},
			"NoTimeout":        {func(c *config.DaybreakConfig) { c.Timeout = 0 }, "daybreak.timeout timeout must be greater than zero"},
		}

		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				conf := validConfig("https://daybreaks.directory")
				tc.mutate(&conf)

				_, err := daybreak.NewClient(conf)
				require.ErrorContains(t, err, tc.err, "expected the invalid config to be rejected")
				require.NotContains(t, err.Error(), clientSecret, "expected the error not to contain the secret")
			})
		}
	})
}

func TestSync(t *testing.T) {
	reply := &daybreak.SyncReply{
		LastModified:     modified,
		Companies:        []*daybreak.Modified{{ID: companyID, Modified: modified}},
		DeletedCompanies: []*daybreak.Modified{{ID: uuid.New(), Modified: modified}},
		Contacts:         []*daybreak.Modified{{ID: contactID, Modified: modified}},
		DeletedContacts:  []*daybreak.Modified{{ID: uuid.New(), Modified: modified}},
	}

	// Returns the sync reply with the Last-Modified header that Daybreak sends.
	syncHandler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Last-Modified", modified.Format(http.TimeFormat))
		writeJSON(w, http.StatusOK, reply)
	}

	t.Run("Full", func(t *testing.T) {
		srv := newFakeDaybreak(t, syncHandler)

		out, lastModified, err := srv.Client().Sync(t.Context(), time.Time{})
		require.NoError(t, err, "expected the sync request to succeed")
		require.Equal(t, reply, out, "expected the sync reply to be decoded")
		require.True(t, modified.Equal(lastModified), "expected the cursor to be the Last-Modified header")

		req := srv.Request(0)
		require.Equal(t, "/v1/sync", req.Path, "expected the sync endpoint to be requested")
		require.Empty(t, req.Header.Get("If-Modified-Since"), "expected no If-Modified-Since header without a cursor")
		require.Equal(t, "no-cache", req.Header.Get("Cache-Control"), "expected the response not to come from an http cache")
	})

	t.Run("Incremental", func(t *testing.T) {
		srv := newFakeDaybreak(t, syncHandler)

		// The cursor is converted to GMT even if it is not in UTC.
		cursor := time.Date(2026, 12, 10, 10, 4, 5, 0, time.FixedZone("EST", -5*60*60))
		_, _, err := srv.Client().Sync(t.Context(), cursor)
		require.NoError(t, err, "expected the sync request to succeed")
		require.Equal(t, "Thu, 10 Dec 2026 15:04:05 GMT", srv.Request(0).Header.Get("If-Modified-Since"), "expected the cursor to be sent as an http date")
	})

	t.Run("NotModified", func(t *testing.T) {
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Last-Modified", modified.Format(http.TimeFormat))
			w.WriteHeader(http.StatusNotModified)
		})

		out, _, err := srv.Client().Sync(t.Context(), modified)
		require.ErrorIs(t, err, daybreak.ErrNotModified, "expected a 304 to return ErrNotModified")
		require.Nil(t, out, "expected no sync reply when nothing has changed")
		require.Equal(t, 1, srv.Attempts(), "expected a 304 not to be retried")
	})

	t.Run("NullLists", func(t *testing.T) {
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Last-Modified", modified.Format(http.TimeFormat))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"last_modified":%q,"companies":null,"deleted_companies":null,"contacts":null,"deleted_contacts":null}`, modified.Format(time.RFC3339))
		})

		out, _, err := srv.Client().Sync(t.Context(), modified.Add(-time.Hour))
		require.NoError(t, err, "expected null lists to be decoded without an error")
		require.Empty(t, out.Companies, "expected null companies to be empty")
		require.Empty(t, out.DeletedCompanies, "expected null deleted companies to be empty")
		require.Empty(t, out.Contacts, "expected null contacts to be empty")
		require.Empty(t, out.DeletedContacts, "expected null deleted contacts to be empty")
	})

	t.Run("NoLastModified", func(t *testing.T) {
		for _, header := range []string{"", "yesterday"} {
			srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
				if header != "" {
					w.Header().Set("Last-Modified", header)
				}
				writeJSON(w, http.StatusOK, reply)
			})

			out, lastModified, err := srv.Client().Sync(t.Context(), time.Time{})
			require.ErrorIs(t, err, daybreak.ErrNoLastModified, "expected an error rather than a cursor from the local clock for header %q", header)
			require.Nil(t, out, "expected no sync reply without a cursor")
			require.True(t, lastModified.IsZero(), "expected no cursor without a Last-Modified header")
		}
	})
}

func TestResources(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected any
		call     func(context.Context, daybreak.Client) (any, error)
	}{
		{
			"ListCompanies", "/v1/companies", []*daybreak.Company{company},
			func(ctx context.Context, c daybreak.Client) (any, error) { return c.ListCompanies(ctx) },
		},
		{
			"RetrieveCompany", "/v1/companies/" + companyID.String(), company,
			func(ctx context.Context, c daybreak.Client) (any, error) { return c.RetrieveCompany(ctx, companyID) },
		},
		{
			"ListCompanyContacts", "/v1/companies/" + companyID.String() + "/contacts", []*daybreak.Contact{contact},
			func(ctx context.Context, c daybreak.Client) (any, error) {
				return c.ListCompanyContacts(ctx, companyID)
			},
		},
		{
			"ListContacts", "/v1/contacts", []*daybreak.Contact{contact},
			func(ctx context.Context, c daybreak.Client) (any, error) { return c.ListContacts(ctx) },
		},
		{
			"RetrieveContact", "/v1/contacts/" + contactID.String(), contact,
			func(ctx context.Context, c daybreak.Client) (any, error) { return c.RetrieveContact(ctx, contactID) },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, tc.expected)
			})

			out, err := tc.call(t.Context(), srv.Client())
			require.NoError(t, err, "expected the request to succeed")
			require.Equal(t, tc.expected, out, "expected the response to be decoded")
			require.Equal(t, tc.path, srv.Request(0).Path, "expected the resource endpoint to be requested")
		})
	}

	t.Run("InvalidJSON", func(t *testing.T) {
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html><body>Login</body></html>")
		})

		_, err := srv.Client().ListCompanies(t.Context())
		require.ErrorContains(t, err, "could not decode daybreak response", "expected a response that is not JSON to return an error")
		require.Equal(t, 1, srv.Attempts(), "expected a decoding error not to be retried")
	})
}

// Tests the authentication errors that the client can cause; the 400 errors cannot be
// caused by the client because it always sends valid headers (see TestStatusErrors).
func TestAuthentication(t *testing.T) {
	ok := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, []*daybreak.Company{})
	}

	t.Run("Signed", func(t *testing.T) {
		srv := newFakeDaybreak(t, ok)
		client := srv.Client()

		for range 2 {
			_, err := client.ListCompanies(t.Context())
			require.NoError(t, err, "expected the signed request to be authenticated")
		}

		first, second := srv.Request(0), srv.Request(1)
		require.Equal(t, "application/json", first.Header.Get("Accept"), "expected JSON to be requested so Daybreak authenticates the license key")
		require.True(t, strings.HasPrefix(first.Header.Get("User-Agent"), "TRISA Envoy/"), "expected the Envoy user agent")
		require.NotEqual(t, first.Header.Get("X-Request-ID"), second.Header.Get("X-Request-ID"), "expected every request to have a unique request ID for the replay cache")
	})

	t.Run("Rejected", func(t *testing.T) {
		tests := []struct {
			name   string
			mutate func(*config.DaybreakConfig)
			opts   []fakeOption
			target error
		}{
			{"WrongSecret", func(c *config.DaybreakConfig) { c.ClientSecret = base64.RawStdEncoding.EncodeToString(otherSecret) }, nil, daybreak.ErrUnauthorized},
			{"UnknownClientID", func(c *config.DaybreakConfig) { c.ClientID = otherID }, nil, daybreak.ErrUnauthorized},
			{"ClockSkew", nil, []fakeOption{withClockSkew(2 * time.Minute)}, daybreak.ErrUnauthorized},
			{"LicenseExpired", nil, []fakeOption{withExpiredLicense()}, daybreak.ErrForbidden},
			{"NoSyncPermission", nil, []fakeOption{withPermissions("daybreak:download")}, daybreak.ErrForbidden},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				srv := newFakeDaybreak(t, ok, tc.opts...)
				conf := validConfig(srv.URL)
				if tc.mutate != nil {
					tc.mutate(&conf)
				}

				_, err := newClient(t, conf).ListCompanies(t.Context())
				require.ErrorIs(t, err, tc.target, "expected the license error from daybreak")
				require.Equal(t, 1, srv.Attempts(), "expected a license error not to be retried")
				require.Zero(t, srv.Requests(), "expected the request not to be authenticated")
			})
		}
	})
}

// The fake Daybreak handler returns each status so that the client error is tested.
func TestStatusErrors(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		message     string
		target      error
		attempts    int
	}{
		{"MissingHeader", http.StatusBadRequest, "application/json", `{"success":false,"error":"missing required header: X-Request-ID"}`, "missing required header: X-Request-ID", daybreak.ErrInvalidRequest, 1},
		{"InvalidTimestamp", http.StatusBadRequest, "application/json", `{"success":false,"error":"invalid request timestamp"}`, "invalid request timestamp", daybreak.ErrInvalidRequest, 1},
		{"MalformedRequestID", http.StatusBadRequest, "application/json", `{"success":false,"error":"invalid request ID"}`, "invalid request ID", daybreak.ErrInvalidRequest, 1},
		{"Unauthorized", http.StatusUnauthorized, "application/json", unauthorizedJSON, unauthorized, daybreak.ErrUnauthorized, 1},
		{"Forbidden", http.StatusForbidden, "application/json", unauthorizedJSON, unauthorized, daybreak.ErrForbidden, 1},
		{"NotFound", http.StatusNotFound, "application/json", `{"success":false,"error":"company not found"}`, "company not found", daybreak.ErrNotFound, 1},
		{"TextError", http.StatusConflict, "text/plain; charset=utf-8", "conflict\n", "conflict", nil, 1},
		{"TooManyRequests", http.StatusTooManyRequests, "", "", "Too Many Requests", nil, 4},
		{"InternalServerError", http.StatusInternalServerError, "application/json", `{"success":false,"error":"an internal error occurred"}`, "an internal error occurred", nil, 4},
		{"BadGatewayHTML", http.StatusBadGateway, "text/html", "<html>bad gateway</html>", "Bad Gateway", nil, 4},
		{"ServiceUnavailable", http.StatusServiceUnavailable, "", "", "Service Unavailable", nil, 4},
	}

	sentinels := []error{daybreak.ErrInvalidRequest, daybreak.ErrUnauthorized, daybreak.ErrForbidden, daybreak.ErrNotFound}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})

			_, err := srv.Client().RetrieveCompany(t.Context(), companyID)
			serr, ok := errors.AsType[*daybreak.StatusError](err)
			require.True(t, ok, "expected a status error, got %v", err)
			require.Equal(t, tc.status, serr.StatusCode, "expected the status code of the response")
			require.Equal(t, tc.message, serr.Message, "expected the error message from the response")
			require.Equal(t, tc.attempts, srv.Attempts(), "expected only 5xx and 429 to be retried")

			for _, sentinel := range sentinels {
				require.Equal(t, sentinel == tc.target, errors.Is(err, sentinel), "expected the status error to match only %v", tc.target)
			}
		})
	}
}

func TestRetries(t *testing.T) {
	t.Run("Recovers", func(t *testing.T) {
		// Fails twice before succeeding; the fake rejects a reused request ID as a
		// replay, so this also checks that every attempt has a new request ID.
		var calls atomic.Int32
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) <= 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			writeJSON(w, http.StatusOK, company)
		})

		out, err := srv.Client().RetrieveCompany(t.Context(), companyID)
		require.NoError(t, err, "expected the request to succeed after retries")
		require.Equal(t, company, out, "expected the response of the successful attempt")
		require.Equal(t, 3, srv.Requests(), "expected three authenticated attempts")
	})

	t.Run("NetworkError", func(t *testing.T) {
		// Accepts connections and closes them without a response.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err, "expected a listener for the closed connections")
		t.Cleanup(func() { ln.Close() })

		var conns atomic.Int32
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				conns.Add(1)
				conn.Close()
			}
		}()

		_, err = newClient(t, validConfig("http://"+ln.Addr().String())).ListCompanies(t.Context())
		require.Error(t, err, "expected the request to fail without a response")
		require.True(t, daybreak.Retryable(err), "expected a network error to be retryable")
		require.Equal(t, int32(4), conns.Load(), "expected at most four attempts for a network error")
	})

	t.Run("CanceledDuringBackoff", func(t *testing.T) {
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		})

		client := srv.Client()
		daybreak.SetRetryInterval(client, time.Hour)

		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := client.ListCompanies(ctx)
		require.ErrorIs(t, err, context.DeadlineExceeded, "expected the context to stop the retries")
		require.Less(t, time.Since(start), 5*time.Second, "expected the request not to wait for the backoff interval")
		require.Equal(t, 1, srv.Attempts(), "expected no retries after the context is done")
	})
}

func TestRetryable(t *testing.T) {
	tests := map[string]struct {
		err       error
		retryable bool
	}{
		"Nil":             {nil, false},
		"NotModified":     {daybreak.ErrNotModified, false},
		"NoLastModified":  {daybreak.ErrNoLastModified, false},
		"Signature":       {fmt.Errorf("%w: wrong key id", daybreak.ErrInvalidSignature), false},
		"BadRequest":      {&daybreak.StatusError{StatusCode: http.StatusBadRequest}, false},
		"Unauthorized":    {&daybreak.StatusError{StatusCode: http.StatusUnauthorized}, false},
		"Forbidden":       {&daybreak.StatusError{StatusCode: http.StatusForbidden}, false},
		"TooManyRequests": {&daybreak.StatusError{StatusCode: http.StatusTooManyRequests}, true},
		"BadGateway":      {&daybreak.StatusError{StatusCode: http.StatusBadGateway}, true},
		"WrappedStatus":   {fmt.Errorf("sync failed: %w", &daybreak.StatusError{StatusCode: http.StatusGatewayTimeout}), true},
		"NetworkError":    {&url.Error{Op: "Get", URL: "https://daybreaks.directory", Err: errors.New("connection reset")}, true},
		"Canceled":        {&url.Error{Op: "Get", URL: "https://daybreaks.directory", Err: context.Canceled}, false},
		"UnknownError":    {errors.New("something went wrong"), false},
	}

	for name, tc := range tests {
		require.Equal(t, tc.retryable, daybreak.Retryable(tc.err), "expected %s to be retryable=%t", name, tc.retryable)
	}
}

func TestResponseSignature(t *testing.T) {
	// Each case modifies the headers of the signed response before it is sent.
	tests := map[string]func(http.Header){
		"Unsigned":         func(h http.Header) { h.Del("Server-Authorization") },
		"NotHawk":          func(h http.Header) { h.Set("Server-Authorization", "Bearer token") },
		"WrongKeyID":       func(h http.Header) { sign(h, otherID, secret, signedHeaders...) },
		"WrongSecret":      func(h http.Header) { sign(h, clientID, otherSecret, signedHeaders...) },
		"ResponseNotBound": func(h http.Header) { sign(h, clientID, secret, "X-Timestamp", "X-Request-ID") },
		"OtherRequest": func(h http.Header) {
			h.Set("X-Request-ID", ulid.Make().String())
			sign(h, clientID, secret, signedHeaders...)
		},
		"StaleTimestamp": func(h http.Header) {
			h.Set("X-Timestamp", time.Now().Add(-2*time.Minute).Format(time.RFC3339))
			sign(h, clientID, secret, signedHeaders...)
		},
		"InvalidTimestamp": func(h http.Header) {
			h.Set("X-Timestamp", "yesterday")
			sign(h, clientID, secret, signedHeaders...)
		},
		"TamperedHeader": func(h http.Header) { h.Set("X-Response-ID", ulid.Make().String()) },
	}

	for name, tamper := range tests {
		t.Run(name, func(t *testing.T) {
			srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, company)
			}, withTamper(tamper))

			out, err := srv.Client().RetrieveCompany(t.Context(), companyID)
			require.ErrorIs(t, err, daybreak.ErrInvalidSignature, "expected the response to be rejected")
			require.Nil(t, out, "expected no data from a response that is not verified")
			require.Equal(t, 1, srv.Attempts(), "expected a signature error not to be retried")
		})
	}

	t.Run("NotModified", func(t *testing.T) {
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		}, withTamper(func(h http.Header) { h.Del("Server-Authorization") }))

		_, _, err := srv.Client().Sync(t.Context(), modified)
		require.ErrorIs(t, err, daybreak.ErrInvalidSignature, "expected a 304 to be verified")
	})

	t.Run("ErrorsNotVerified", func(t *testing.T) {
		// Daybreak does not sign responses to requests that fail authentication.
		srv := newFakeDaybreak(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusNotFound, &daybreak.Reply{Error: "company not found"})
		}, withTamper(func(h http.Header) { h.Del("Server-Authorization") }))

		_, err := srv.Client().RetrieveCompany(t.Context(), companyID)
		require.ErrorIs(t, err, daybreak.ErrNotFound, "expected an unsigned error response to return the status error")
	})
}

//===========================================================================
// Fake Daybreak Server
//===========================================================================

const unauthorized = "you do not have permission to access this resource"

var (
	unauthorizedJSON = fmt.Sprintf(`{"success":false,"error":%q}`, unauthorized)

	// The headers that Daybreak signs in the Server-Authorization response header.
	signedHeaders = []string{"X-Response-ID", "X-Timestamp", "X-Request-ID"}
)

// fakeDaybreak is a test server that authenticates license requests the same way as
// Daybreak before passing them to the handler, and signs every authenticated response
// with the license secret. It counts every attempt and records the path and headers of
// every authenticated request.
type fakeDaybreak struct {
	*httptest.Server
	t       *testing.T
	handler http.HandlerFunc

	expired     bool                // the license has expired
	permissions []string            // the permissions of the license
	skew        time.Duration       // the offset of the server clock from the system clock
	tamper      func(h http.Header) // modifies the signed response headers

	mu       sync.Mutex          // protects the fields below
	attempts int                 // the number of requests received
	requests []recordedRequest   // the authenticated requests
	seen     map[string]struct{} // the request IDs already used (the replay cache)
}

type recordedRequest struct {
	Path   string
	Header http.Header
}

type fakeOption func(*fakeDaybreak)

func withExpiredLicense() fakeOption {
	return func(f *fakeDaybreak) { f.expired = true }
}

func withPermissions(permissions ...string) fakeOption {
	return func(f *fakeDaybreak) { f.permissions = permissions }
}

func withClockSkew(skew time.Duration) fakeOption {
	return func(f *fakeDaybreak) { f.skew = skew }
}

func withTamper(tamper func(http.Header)) fakeOption {
	return func(f *fakeDaybreak) { f.tamper = tamper }
}

func newFakeDaybreak(t *testing.T, handler http.HandlerFunc, opts ...fakeOption) *fakeDaybreak {
	f := &fakeDaybreak{
		t:           t,
		handler:     handler,
		permissions: []string{"daybreak:sync", "daybreak:download"},
		seen:        make(map[string]struct{}),
	}

	for _, opt := range opts {
		opt(f)
	}

	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeDaybreak) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.attempts++
	f.mu.Unlock()

	// Daybreak authenticates the license key of requests that accept JSON or a zip
	// archive; requests that accept HTML are redirected to the login page.
	if accept := r.Header.Get("Accept"); accept != "application/json" && accept != "application/zip" {
		http.Redirect(w, r, "/login", http.StatusTemporaryRedirect)
		return
	}

	if status, message := f.authenticate(r); status != http.StatusOK {
		writeJSON(w, status, &daybreak.Reply{Error: message})
		return
	}

	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{Path: r.URL.Path, Header: r.Header.Clone()})
	f.mu.Unlock()

	// Sign the response before the handler writes the status and body.
	h := w.Header()
	h.Set("X-Response-ID", ulid.Make().String())
	h.Set("X-Timestamp", f.now().Format(time.RFC3339))
	h.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	sign(h, clientID, secret, signedHeaders...)

	if f.tamper != nil {
		f.tamper(h)
	}

	f.handler(w, r)
}

// Authenticates the request with the same checks and status codes as Daybreak.
func (f *fakeDaybreak) authenticate(r *http.Request) (status int, message string) {
	for _, header := range []string{"Authorization", "X-Request-ID", "X-Timestamp"} {
		if r.Header.Get(header) == "" {
			return http.StatusBadRequest, "missing required header: " + header
		}
	}

	timestamp, err := time.Parse(time.RFC3339, r.Header.Get("X-Timestamp"))
	if err != nil {
		return http.StatusBadRequest, "invalid request timestamp"
	}

	if f.now().Sub(timestamp).Abs() > 90*time.Second {
		return http.StatusUnauthorized, unauthorized
	}

	token, err := hawk.Parse(r.Header.Get("Authorization"))
	if err != nil {
		return http.StatusUnauthorized, unauthorized
	}

	if !slices.Contains(token.Headers(), "x-request-id") || !slices.Contains(token.Headers(), "x-timestamp") {
		return http.StatusUnauthorized, unauthorized
	}

	// The fake only has the license for the test client ID.
	if _, err := ulid.Parse(token.KeyID()); err != nil || token.KeyID() != clientID {
		return http.StatusUnauthorized, unauthorized
	}

	token.Collect(r.Header)
	if verified, err := token.Verify(secret); err != nil || !verified {
		return http.StatusUnauthorized, unauthorized
	}

	if f.expired {
		return http.StatusForbidden, unauthorized
	}

	requestID := r.Header.Get("X-Request-ID")
	if _, uerr := uuid.Parse(requestID); uerr != nil {
		if _, lerr := ulid.ParseStrict(requestID); lerr != nil {
			return http.StatusBadRequest, "invalid request ID"
		}
	}

	f.mu.Lock()
	_, replay := f.seen[requestID]
	f.seen[requestID] = struct{}{}
	f.mu.Unlock()

	if replay {
		return http.StatusUnauthorized, unauthorized
	}

	if !slices.Contains(f.permissions, "daybreak:sync") {
		return http.StatusForbidden, unauthorized
	}
	return http.StatusOK, ""
}

func (f *fakeDaybreak) now() time.Time {
	return time.Now().Add(f.skew)
}

// Client returns a Daybreak client with valid credentials for the fake server.
func (f *fakeDaybreak) Client() daybreak.Client {
	return newClient(f.t, validConfig(f.URL))
}

// Request returns the ith authenticated request received by the server.
func (f *fakeDaybreak) Request(i int) recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Greater(f.t, len(f.requests), i, "expected the server to authenticate at least %d requests", i+1)
	return f.requests[i]
}

// Requests returns the number of authenticated requests received by the server.
func (f *fakeDaybreak) Requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// Attempts returns the number of requests received by the server.
func (f *fakeDaybreak) Attempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

// Signs the headers with the key in the Server-Authorization header.
func sign(h http.Header, keyID string, key []byte, headers ...string) {
	mac := hawk.New(keyID, key)
	for _, header := range headers {
		mac.Append(header, h.Get(header))
	}

	auth, _ := mac.Authorization()
	h.Set("Server-Authorization", auth)
}

//===========================================================================
// Helpers
//===========================================================================

func validConfig(endpoint string) config.DaybreakConfig {
	return config.DaybreakConfig{
		Enabled:      true,
		Endpoint:     endpoint,
		ClientID:     clientID,
		ClientSecret: clientSecret,
		SyncInterval: 1 * time.Hour,
		SyncJitter:   1 * time.Minute,
		Timeout:      1 * time.Minute,
	}
}

// Creates a client that retries without waiting for the real backoff intervals.
func newClient(t *testing.T, conf config.DaybreakConfig) daybreak.Client {
	client, err := daybreak.NewClient(conf)
	require.NoError(t, err, "expected a daybreak client to be created")
	daybreak.SetRetryInterval(client, time.Millisecond)
	return client
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}
