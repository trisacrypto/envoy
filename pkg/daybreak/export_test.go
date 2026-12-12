package daybreak

import (
	"context"
	"time"

	"github.com/trisacrypto/envoy/pkg/audit"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
)

// SetRetryInterval sets the initial interval of the exponential backoff between
// retries so that tests do not wait for the real backoff intervals.
func SetRetryInterval(c Client, interval time.Duration) {
	c.(*APIv1).retryInterval = interval
}

// ApplyChanges upserts the companies and contacts and saves the sync state in a single
// transaction, the same way a sync does but without requesting the changes.
func ApplyChanges(ctx context.Context, db store.Store, companies []*Company, contacts []*Contact) (*models.DaybreakSync, error) {
	state := &models.DaybreakSync{}
	ctx = audit.WithActor(ctx, syncActorID, enum.ActorSystem)
	if err := NewSyncTask(nil, db).apply(ctx, state, &changes{companies: companies, contacts: contacts}, time.Now()); err != nil {
		return nil, err
	}
	return state, nil
}
