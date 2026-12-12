package daybreak

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

var (
	ErrNotEnabled       = errors.New("daybreak is not enabled")
	ErrNotModified      = errors.New("daybreak has not been modified since the last sync")
	ErrNoLastModified   = errors.New("daybreak sync reply does not have a valid Last-Modified header")
	ErrInvalidSignature = errors.New("daybreak response signature could not be verified")
	ErrSyncInProgress   = errors.New("a daybreak sync is already running")
	ErrSchedulerRunning = errors.New("the daybreak sync scheduler is already running")

	// Daybreak returns 400 when the request is missing the Authorization, X-Request-ID,
	// or X-Timestamp header, the X-Timestamp is not RFC 3339, or the X-Request-ID is
	// not a UUID or ULID. These are errors in the client, so retrying will not help.
	ErrInvalidRequest = errors.New("daybreak rejected the request as invalid")

	// Daybreak returns 401 when the license credentials are rejected: the signature is
	// invalid or does not sign X-Request-ID and X-Timestamp, the client ID is unknown,
	// the request ID was already used, or the clock of the Envoy host is more than 90
	// seconds from Daybreak's clock (the host must run NTP).
	ErrUnauthorized = errors.New("daybreak license credentials were rejected: check the client id and secret, and that the system clock is synchronized")

	// Daybreak returns 403 when the request is signed correctly but the license has
	// expired, or the license does not have the permission for the route (e.g. the
	// daybreak:sync permission).
	ErrForbidden = errors.New("daybreak license has expired or does not have the daybreak:sync permission")

	// Daybreak returns 404 when a company or contact does not exist; e.g. because it
	// was deleted after it was listed in the sync reply.
	ErrNotFound = errors.New("daybreak resource not found")
)

// StatusError is returned when Daybreak responds with an unsuccessful HTTP status code
// other than 304 Not Modified, with the error message from the response body. Use
// errors.Is with ErrInvalidRequest (400), ErrUnauthorized (401), ErrForbidden (403),
// or ErrNotFound (404) to check for the errors that Daybreak returns.
type StatusError struct {
	StatusCode int
	Message    string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("daybreak request failed [%d]: %s", e.StatusCode, e.Message)
}

// Is matches the status code of the error to the Daybreak error sentinels.
func (e *StatusError) Is(target error) bool {
	switch target {
	case ErrInvalidRequest:
		return e.StatusCode == http.StatusBadRequest
	case ErrUnauthorized:
		return e.StatusCode == http.StatusUnauthorized
	case ErrForbidden:
		return e.StatusCode == http.StatusForbidden
	case ErrNotFound:
		return e.StatusCode == http.StatusNotFound
	default:
		return false
	}
}

// Retryable returns true if a failed request may succeed if it is retried with backoff:
// Daybreak is unavailable (5xx), is rate limiting the client (429), or the request
// could not be sent or the response could not be received over the network. Canceled
// requests and all other errors, including license errors, are not retryable.
func Retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}

	if serr, ok := errors.AsType[*StatusError](err); ok {
		return serr.StatusCode >= http.StatusInternalServerError || serr.StatusCode == http.StatusTooManyRequests
	}

	// The http client wraps all transport errors in a url.Error. Credential errors from
	// the hawk transport are also wrapped, but the credentials are validated when the
	// client is created, so only network errors are expected here.
	if _, ok := errors.AsType[*url.Error](err); ok {
		return true
	}
	return false
}

// LicenseError returns true if Daybreak rejected the license (401 or 403); syncs will
// keep failing until the license credentials, the license, or the clock are fixed.
func LicenseError(err error) bool {
	return errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbidden)
}
