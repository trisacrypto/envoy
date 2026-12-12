package daybreak

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/trisacrypto/envoy/pkg/audit"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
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

// Missing returns the Daybreak companies and contacts in the store that are not in the
// complete dataset, the records that a full sync removes.
func Missing(ctx context.Context, db store.Store, companies []*Company, contacts []*Contact) (deletedCompanies, deletedContacts []uuid.UUID, err error) {
	var tx txn.Txn
	if tx, err = db.Begin(ctx, &sql.TxOptions{ReadOnly: true}); err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	return missing(tx, companies, contacts)
}
