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

// Changes are the records fetched from Daybreak for a sync.
type Changes struct {
	Full             bool
	Companies        []*Company
	Contacts         []*Contact
	DeletedCompanies []uuid.UUID
	DeletedContacts  []uuid.UUID
}

// FetchChanges fetches the records for a sync with the cursor and sync reply.
func FetchChanges(ctx context.Context, client Client, cursor time.Time, reply *SyncReply) (*Changes, error) {
	out, err := NewSyncTask(client, nil).fetch(ctx, cursor, reply)
	if err != nil {
		return nil, err
	}
	return &Changes{
		Full:             out.full,
		Companies:        out.companies,
		Contacts:         out.contacts,
		DeletedCompanies: out.deletedCompanies,
		DeletedContacts:  out.deletedContacts,
	}, nil
}

// RemoveRecords removes the deleted companies and contacts and saves the sync state in
// a single transaction, the same way a sync does but without requesting the changes.
func RemoveRecords(ctx context.Context, db store.Store, companies, contacts []uuid.UUID) (*models.DaybreakSync, error) {
	state := &models.DaybreakSync{}
	ctx = audit.WithActor(ctx, syncActorID, enum.ActorSystem)
	if err := NewSyncTask(nil, db).apply(ctx, state, &changes{deletedCompanies: companies, deletedContacts: contacts}, time.Now()); err != nil {
		return nil, err
	}
	return state, nil
}

// NewTestScheduler creates a scheduler that runs the sync function instead of a sync
// task, so that tests can control the result and duration of each sync.
func NewTestScheduler(interval, jitter time.Duration, sync func(context.Context) (*models.DaybreakSync, error)) *Scheduler {
	return &Scheduler{interval: interval, jitter: jitter, sync: sync}
}

// NextSync returns the delay until the next scheduled sync.
func NextSync(s *Scheduler) time.Duration {
	return s.next()
}
