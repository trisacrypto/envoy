package daybreak

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/trisacrypto/envoy/pkg/audit"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"go.rtnl.ai/ulid"
)

// An incremental sync with more changed companies than this fetches the full dataset.
const fullSyncThreshold = 64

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
type changes struct {
	full             bool        // the changes are the complete dataset: local records not in it are deleted
	companies        []*Company  // companies to insert or update
	contacts         []*Contact  // contacts of the companies to insert or update
	deletedCompanies []uuid.UUID // companies deleted from Daybreak
	deletedContacts  []uuid.UUID // contacts deleted from Daybreak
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
// If there is no cursor or more than fullSyncThreshold companies changed, the full
// dataset is fetched (two requests) instead of each changed company and its contacts
// (two requests per company).
func (s *SyncTask) fetch(ctx context.Context, cursor time.Time, reply *SyncReply) (*changes, error) {
	if cursor.IsZero() || len(reply.Companies) > fullSyncThreshold {
		return s.fetchAll(ctx)
	}
	return s.fetchChanged(ctx, reply)
}

// Fetch the companies that changed since the last sync with all of their contacts;
// Daybreak updates the modified time of a company when any of its contacts change, so
// changed contacts are fetched with their company. A company that is not found was
// deleted after the sync request and is skipped; the next sync lists it as deleted.
func (s *SyncTask) fetchChanged(ctx context.Context, reply *SyncReply) (out *changes, err error) {
	out = &changes{}
	for _, changed := range reply.Companies {
		var (
			company  *Company
			contacts []*Contact
		)

		if company, err = s.client.RetrieveCompany(ctx, changed.ID); err == nil {
			contacts, err = s.client.ListCompanyContacts(ctx, changed.ID)
		}

		if err != nil {
			if errors.Is(err, ErrNotFound) {
				log.Debug().Str("company_id", changed.ID.String()).Msg("skipping daybreak company that was deleted during the sync")
				continue
			}
			return nil, err
		}

		out.companies = append(out.companies, company)
		out.contacts = append(out.contacts, contacts...)
	}

	for _, deleted := range reply.DeletedCompanies {
		out.deletedCompanies = append(out.deletedCompanies, deleted.ID)
	}

	for _, deleted := range reply.DeletedContacts {
		out.deletedContacts = append(out.deletedContacts, deleted.ID)
	}
	return out, nil
}

// Fetch every company and contact from Daybreak for a full sync. Records that are
// deleted between the sync request and the list requests are not in the dataset, so
// they are removed; deleting records is idempotent so that the next sync can list
// them as deleted again.
func (s *SyncTask) fetchAll(ctx context.Context) (out *changes, err error) {
	out = &changes{full: true}
	if out.companies, err = s.client.ListCompanies(ctx); err != nil {
		return nil, err
	}

	if out.contacts, err = s.client.ListContacts(ctx); err != nil {
		return nil, err
	}
	return out, nil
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
func (s *SyncTask) applyChanges(tx txn.Txn, state *models.DaybreakSync, changes *changes) (err error) {
	if err = upsert(tx, state, changes.companies, changes.contacts); err != nil {
		return err
	}

	// A full sync removes the local records that are no longer in Daybreak.
	if changes.full {
		if changes.deletedCompanies, changes.deletedContacts, err = missing(tx, changes.companies, changes.contacts); err != nil {
			return err
		}
	}

	return remove(tx, state, changes.deletedCompanies, changes.deletedContacts)
}

// Returns the Daybreak companies and contacts that are stored locally but are not in
// the complete Daybreak dataset.
func missing(tx txn.Txn, companies []*Company, contacts []*Contact) (deletedCompanies, deletedContacts []uuid.UUID, err error) {
	var local map[uuid.UUID]ulid.ULID
	if local, err = tx.ListDaybreakCounterparties(); err != nil {
		return nil, nil, err
	}

	for _, company := range companies {
		delete(local, company.ID)
	}

	for companyID := range local {
		deletedCompanies = append(deletedCompanies, companyID)
	}

	if local, err = tx.ListDaybreakContacts(); err != nil {
		return nil, nil, err
	}

	for _, contact := range contacts {
		delete(local, contact.ID)
	}

	for contactID := range local {
		deletedContacts = append(deletedContacts, contactID)
	}
	return deletedCompanies, deletedContacts, nil
}

// Remove the companies and contacts that were deleted from Daybreak.
func remove(tx txn.Txn, state *models.DaybreakSync, companies, contacts []uuid.UUID) error {
	// TODO(sc-41890): delete the records, or convert companies with transactions (step 9).
	return nil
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
