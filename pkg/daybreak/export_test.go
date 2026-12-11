package daybreak

import "time"

// SetRetryInterval sets the initial interval of the exponential backoff between
// retries so that tests do not wait for the real backoff intervals.
func SetRetryInterval(c Client, interval time.Duration) {
	c.(*APIv1).retryInterval = interval
}
