package daybreak

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/trisacrypto/envoy/pkg/audit"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
)

// The actor that is recorded in the compliance audit log for changes made by the sync.
var syncActorID = []byte("daybreak.Sync")

// SyncTask runs a single sync of the Daybreak counterparty dataset into the store. The
// task requests the changes since the cursor of the last sync, fetches the changed
// records, then applies them and the new cursor in a single transaction so that the
// sync is applied completely or not at all. The cursor is always the Last-Modified
// time returned by Daybreak and never the local clock.
type SyncTask struct {
	client Client
	store  store.Store
}

// NewSyncTask creates a task that syncs the changes from the Daybreak client into the
// store when it is run; it does not schedule syncs.
func NewSyncTask(client Client, db store.Store) *SyncTask {
	return &SyncTask{client: client, store: db}
}

// Changes are the Daybreak records to apply in a single sync. They are fetched before
// the transaction is opened so that the database is not locked by network requests.
//
// TODO(sc-41890): add the deleted companies and contacts (steps 8 and 9).
type changes struct {
	full      bool       // the changes are the complete dataset: local records not in it are deleted
	companies []*Company // companies to insert or update
	contacts  []*Contact // contacts of the companies to insert or update
}

// Run executes the sync and returns the sync state that was recorded. The state
// is recorded for every sync that reaches Daybreak, including when nothing has
// changed or when the sync fails. A full sync is run if there is no cursor.
//
// The returned error is a license error (see LicenseError) if the license is
// rejected by Daybreak; syncs should not be retried until the license is fixed.
func (s *SyncTask) Run(ctx context.Context) (state *models.DaybreakSync, err error) {
	ctx = audit.WithActor(ctx, syncActorID, enum.ActorSystem)

	// If the sync state cannot be read, the sync cannot be recorded either.
	if state, err = s.state(ctx); err != nil {
		return nil, err
	}

	var cursor time.Time
	if state.Cursor.Valid {
		cursor = state.Cursor.Time
	}

	// Reset the results of the last sync, keeping its cursor.
	state.Started = sql.NullTime{Time: time.Now(), Valid: true}
	state.Finished = sql.NullTime{}
	state.Result, state.Error = "", ""
	state.Inserted, state.Updated, state.Deleted, state.Skipped = 0, 0, 0, 0

	var (
		reply        *SyncReply
		lastModified time.Time
	)

	if reply, lastModified, err = s.client.Sync(ctx, cursor); err != nil {
		return s.record(ctx, state, err)
	}

	var changes *changes
	if changes, err = s.fetch(ctx, cursor, reply); err != nil {
		return s.record(ctx, state, err)
	}

	if err = s.apply(ctx, state, changes, lastModified); err != nil {
		return s.record(ctx, state, err)
	}

	log.Info().
		Time("cursor", lastModified).
		Bool("full", changes.full).
		Int("inserted", state.Inserted).
		Int("updated", state.Updated).
		Int("deleted", state.Deleted).
		Int("skipped", state.Skipped).
		Msg("daybreak sync complete")
	return state, nil
}

// Read the sync state in a read-only transaction.
func (s *SyncTask) state(ctx context.Context) (state *models.DaybreakSync, err error) {
	var tx txn.Txn
	if tx, err = s.store.Begin(ctx, &sql.TxOptions{ReadOnly: true}); err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if state, err = tx.RetrieveDaybreakSync(); err != nil {
		return nil, err
	}
	return state, tx.Commit()
}

// Fetch the records that changed since the cursor from Daybreak.
func (s *SyncTask) fetch(ctx context.Context, cursor time.Time, reply *SyncReply) (*changes, error) {
	// TODO(sc-41890): fetch the full dataset (step 7) and incremental changes (step 8).
	return &changes{full: cursor.IsZero()}, nil
}

// Apply the changes and save the new cursor in a single transaction; if anything
// fails, the transaction is rolled back and the cursor is not changed.
func (s *SyncTask) apply(ctx context.Context, state *models.DaybreakSync, changes *changes, lastModified time.Time) (err error) {
	var tx txn.Txn
	if tx, err = s.store.Begin(ctx, nil); err != nil {
		return err
	}
	defer tx.Rollback()

	// Work on a copy so that the counts and cursor are only reported if committed.
	applied := *state
	if err = s.applyChanges(tx, &applied, changes); err != nil {
		return err
	}

	applied.Cursor = sql.NullTime{Time: lastModified, Valid: true}
	applied.Finished = sql.NullTime{Time: time.Now(), Valid: true}
	applied.Result = models.SyncResultSuccess

	if err = tx.UpdateDaybreakSync(&applied); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return err
	}

	*state = applied
	return nil
}

// Apply the changes to the store, counting the records in the sync state.
func (s *SyncTask) applyChanges(tx txn.Txn, state *models.DaybreakSync, changes *changes) error {
	// TODO(sc-41890): full sync deletes (step 7) and deletes (step 9).
	return upsert(tx, state, changes.companies, changes.contacts)
}

// Record the result of a sync that did not apply any changes in its own transaction.
// The cursor is not changed. The sync error is returned (nil if Daybreak has not
// changed); if the state cannot be recorded, that error is logged instead.
func (s *SyncTask) record(ctx context.Context, state *models.DaybreakSync, err error) (*models.DaybreakSync, error) {
	state.Finished = sql.NullTime{Time: time.Now(), Valid: true}
	state.Inserted, state.Updated, state.Deleted, state.Skipped = 0, 0, 0, 0

	switch {
	case errors.Is(err, ErrNotModified):
		state.Result = models.SyncResultNotModified
		err = nil
	case errors.Is(err, ErrUnauthorized):
		state.Result = models.SyncResultUnauthorized
	case errors.Is(err, ErrForbidden):
		state.Result = models.SyncResultForbidden
	default:
		state.Result = models.SyncResultFailed
	}

	if err != nil {
		state.Error = err.Error()
		log.Warn().Err(err).Str("result", state.Result).Msg("daybreak sync failed")
	} else {
		log.Debug().Msg("daybreak has not changed since the last sync")
	}

	if rerr := s.save(ctx, state); rerr != nil {
		log.Error().Err(rerr).Str("result", state.Result).Msg("could not record the result of the daybreak sync")
	}
	return state, err
}

// Save the sync state in its own transaction.
func (s *SyncTask) save(ctx context.Context, state *models.DaybreakSync) (err error) {
	var tx txn.Txn
	if tx, err = s.store.Begin(ctx, nil); err != nil {
		return err
	}
	defer tx.Rollback()

	if err = tx.UpdateDaybreakSync(state); err != nil {
		return err
	}
	return tx.Commit()
}
