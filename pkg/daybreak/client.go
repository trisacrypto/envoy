package daybreak

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/trisacrypto/envoy/pkg"
	"github.com/trisacrypto/envoy/pkg/config"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/hawk"
)

// Client is the subset of the Daybreak v1 API that Envoy uses to sync the Daybreak
// counterparty dataset. Every request is signed with the license key using Hawk, and
// every successful response must be signed by Daybreak with the same license key.
type Client interface {
	// Sync lists the companies and contacts changed or deleted since ifModifiedSince,
	// or every company and contact if ifModifiedSince is zero. It returns the server's
	// Last-Modified time to use as the cursor for the next sync, or ErrNotModified if
	// nothing has changed since ifModifiedSince.
	Sync(ctx context.Context, ifModifiedSince time.Time) (reply *SyncReply, lastModified time.Time, err error)
	ListCompanies(ctx context.Context) ([]*Company, error)
	RetrieveCompany(ctx context.Context, id uuid.UUID) (*Company, error)
	ListCompanyContacts(ctx context.Context, companyID uuid.UUID) ([]*Contact, error)
	ListContacts(ctx context.Context) ([]*Contact, error)
	RetrieveContact(ctx context.Context, id uuid.UUID) (*Contact, error)
}

const (
	syncEP            = "/v1/sync"
	companiesEP       = "/v1/companies"
	companyContactsEP = "/v1/companies/%s/contacts"
	contactsEP        = "/v1/contacts"

	// Headers used to authenticate requests and responses.
	headerRequestID           = "X-Request-ID"
	headerResponseID          = "X-Response-ID"
	headerTimestamp           = "X-Timestamp"
	headerServerAuthorization = "Server-Authorization"

	// Daybreak rejects requests with a timestamp more than 90 seconds from its clock;
	// responses with a timestamp outside of the same window are also rejected.
	hawkWindow = 90 * time.Second

	// Requests that fail with a retryable error are retried with exponential backoff
	// at most 3 times, so that at most 4 attempts are made.
	maxRetries       = 3
	retryInterval    = 1 * time.Second
	maxRetryInterval = 30 * time.Second

	// Limits how much of an error response body is read for the error message.
	maxErrorBody = 64 * 1024
)

var (
	userAgent = "TRISA Envoy/" + pkg.Version(true)

	// The headers that Daybreak must sign in the Server-Authorization header.
	responseSignedHeaders = []string{headerResponseID, headerTimestamp, headerRequestID}
)

// APIv1 implements the Client interface for the Daybreak v1 API.
type APIv1 struct {
	endpoint      *url.URL      // the base url for all requests
	client        *http.Client  // signs requests with the license key using the hawk transport
	clientID      string        // the client ID of the license key, used to verify responses
	secret        []byte        // the decoded license secret, used to verify responses
	retryInterval time.Duration // the initial interval of the exponential backoff between retries
}

var _ Client = (*APIv1)(nil)

// NewClient creates a Daybreak API client that signs every request with the license
// key in the config. Daybreak must be enabled, and the config is validated when the
// client is created so that an invalid license key is reported here rather than on
// every request.
func NewClient(conf config.DaybreakConfig) (_ Client, err error) {
	if !conf.Enabled {
		return nil, ErrNotEnabled
	}

	if err = conf.Validate(); err != nil {
		return nil, err
	}

	c := &APIv1{
		clientID:      conf.ClientID,
		retryInterval: retryInterval,
	}

	if c.endpoint, err = url.Parse(conf.Endpoint); err != nil {
		return nil, fmt.Errorf("could not parse daybreak endpoint: %w", err)
	}

	creds := conf.Credentials()
	if c.secret, err = creds.Key(creds.ClientID); err != nil {
		return nil, fmt.Errorf("invalid daybreak license credentials: %w", err)
	}

	c.client = &http.Client{
		// The hawk transport adds an X-Timestamp header to every request and signs it
		// along with the X-Request-ID header in the Authorization header.
		Transport: &hawk.Transport{Credentials: creds},
		Timeout:   conf.Timeout,
	}
	return c, nil
}

//===========================================================================
// Client Methods
//===========================================================================

func (c *APIv1) Sync(ctx context.Context, ifModifiedSince time.Time) (out *SyncReply, lastModified time.Time, err error) {
	var req *http.Request
	if req, err = c.newRequest(ctx, syncEP); err != nil {
		return nil, time.Time{}, err
	}

	// The cursor is the Last-Modified time from a previous sync, so it is sent back to
	// Daybreak in the same HTTP date format (whole seconds in GMT).
	if !ifModifiedSince.IsZero() {
		req.Header.Set("If-Modified-Since", ifModifiedSince.UTC().Format(http.TimeFormat))
	}

	out = &SyncReply{}

	var rep *http.Response
	if rep, err = c.do(req, out); err != nil {
		return nil, time.Time{}, err
	}

	// The cursor must always come from the server's clock, never from the local clock.
	if lastModified, err = http.ParseTime(rep.Header.Get("Last-Modified")); err != nil {
		return nil, time.Time{}, ErrNoLastModified
	}
	return out, lastModified, nil
}

func (c *APIv1) ListCompanies(ctx context.Context) (out []*Company, err error) {
	if err = c.get(ctx, companiesEP, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *APIv1) RetrieveCompany(ctx context.Context, id uuid.UUID) (out *Company, err error) {
	if err = c.get(ctx, companiesEP+"/"+id.String(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *APIv1) ListCompanyContacts(ctx context.Context, companyID uuid.UUID) (out []*Contact, err error) {
	if err = c.get(ctx, fmt.Sprintf(companyContactsEP, companyID), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *APIv1) ListContacts(ctx context.Context) (out []*Contact, err error) {
	if err = c.get(ctx, contactsEP, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *APIv1) RetrieveContact(ctx context.Context, id uuid.UUID) (out *Contact, err error) {
	if err = c.get(ctx, contactsEP+"/"+id.String(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

//===========================================================================
// Helpers
//===========================================================================

// Sends a GET request to the path and decodes the JSON response into out.
func (c *APIv1) get(ctx context.Context, path string, out any) (err error) {
	var req *http.Request
	if req, err = c.newRequest(ctx, path); err != nil {
		return err
	}

	_, err = c.do(req, out)
	return err
}

// Creates a GET request for the path; all of the Daybreak sync endpoints are GETs.
func (c *APIv1) newRequest(ctx context.Context, path string) (req *http.Request, err error) {
	endpoint := c.endpoint.ResolveReference(&url.URL{Path: path})
	if req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil); err != nil {
		return nil, fmt.Errorf("could not create daybreak request: %w", err)
	}

	req.Header.Set("User-Agent", userAgent)

	// Daybreak authenticates requests that accept JSON with the license key; requests
	// that accept HTML are treated as browser requests and redirected to the login page.
	req.Header.Set("Accept", "application/json")

	// Daybreak responses must not be served from an HTTP cache; the sync cursor is
	// the only cache state that Envoy keeps.
	req.Header.Set("Cache-Control", "no-cache")
	return req, nil
}

// Executes the request, retrying with exponential backoff if the request fails with a
// retryable error, and decodes a successful JSON response into out. Returns
// ErrNotModified for a 304 response and a StatusError for any other non-2xx response.
func (c *APIv1) do(req *http.Request, out any) (*http.Response, error) {
	attempt := func() (rep *http.Response, err error) {
		if rep, err = c.attempt(req, out); err != nil && !Retryable(err) {
			return rep, backoff.Permanent(err)
		}
		return rep, err
	}

	retry := backoff.NewExponentialBackOff(
		backoff.WithInitialInterval(c.retryInterval),
		backoff.WithMaxInterval(maxRetryInterval),
		backoff.WithMaxElapsedTime(0),
	)

	notify := func(err error, delay time.Duration) {
		log.Warn().Err(err).Str("path", req.URL.Path).Dur("delay", delay).Msg("daybreak request failed, retrying")
	}

	return backoff.RetryNotifyWithData(attempt, backoff.WithContext(backoff.WithMaxRetries(retry, maxRetries), req.Context()), notify)
}

// Makes a single attempt to execute the request. Every attempt has a new request ID
// because Daybreak rejects a request ID that it has already seen as a replay.
func (c *APIv1) attempt(req *http.Request, out any) (rep *http.Response, err error) {
	requestID := ulid.Make().String()
	req.Header.Set(headerRequestID, requestID)

	if rep, err = c.client.Do(req); err != nil {
		return nil, fmt.Errorf("could not execute daybreak request: %w", err)
	}
	defer rep.Body.Close()

	// Daybreak signs every response to an authenticated request, but responses to
	// requests that fail authentication (and errors from proxies) are not signed, so
	// only successful responses are verified.
	if rep.StatusCode == http.StatusNotModified || (rep.StatusCode >= 200 && rep.StatusCode < 300) {
		if err = c.verify(rep, requestID); err != nil {
			return nil, err
		}
	}

	if rep.StatusCode == http.StatusNotModified {
		return rep, ErrNotModified
	}

	if rep.StatusCode < 200 || rep.StatusCode >= 300 {
		return rep, newStatusError(rep)
	}

	if out != nil {
		if err = json.NewDecoder(rep.Body).Decode(out); err != nil {
			return rep, fmt.Errorf("could not decode daybreak response: %w", err)
		}
	}
	return rep, nil
}

// Verifies the Server-Authorization header of the response to authenticate Daybreak.
// Daybreak signs the X-Response-ID, X-Timestamp, and X-Request-ID response headers
// with the license secret. The X-Request-ID must be the ID of the request so that a
// signed response cannot be replayed for a different request.
func (c *APIv1) verify(rep *http.Response, requestID string) (err error) {
	var token *hawk.Token
	if token, err = hawk.Parse(rep.Header.Get(headerServerAuthorization)); err != nil {
		return fmt.Errorf("%w: invalid or missing Server-Authorization header", ErrInvalidSignature)
	}

	if token.KeyID() != c.clientID {
		return fmt.Errorf("%w: signed with the wrong key id", ErrInvalidSignature)
	}

	for _, header := range responseSignedHeaders {
		if !slices.ContainsFunc(token.Headers(), func(signed string) bool { return strings.EqualFold(signed, header) }) {
			return fmt.Errorf("%w: %s is not signed", ErrInvalidSignature, header)
		}
	}

	if rep.Header.Get(headerRequestID) != requestID {
		return fmt.Errorf("%w: response is for a different request", ErrInvalidSignature)
	}

	var timestamp time.Time
	if timestamp, err = time.Parse(time.RFC3339, rep.Header.Get(headerTimestamp)); err != nil {
		return fmt.Errorf("%w: invalid response timestamp", ErrInvalidSignature)
	}

	if time.Since(timestamp).Abs() > hawkWindow {
		return fmt.Errorf("%w: response timestamp is more than 90 seconds from the system clock", ErrInvalidSignature)
	}

	token.Collect(rep.Header)
	if ok, err := token.Verify(c.secret); err != nil || !ok {
		return fmt.Errorf("%w: signature does not match the license secret", ErrInvalidSignature)
	}
	return nil
}

// Creates a StatusError using the error message from the response body if there is
// one; otherwise the standard text for the status code is used as the message.
func newStatusError(rep *http.Response) *StatusError {
	serr := &StatusError{StatusCode: rep.StatusCode}
	body, _ := io.ReadAll(io.LimitReader(rep.Body, maxErrorBody))

	mediatype, _, _ := mime.ParseMediaType(rep.Header.Get("Content-Type"))
	switch mediatype {
	case "application/json":
		reply := &Reply{}
		if json.Unmarshal(body, reply) == nil {
			serr.Message = reply.Error
		}
	case "text/plain":
		serr.Message = strings.TrimSpace(string(body))
	}

	if serr.Message == "" {
		serr.Message = http.StatusText(rep.StatusCode)
	}
	return serr
}
