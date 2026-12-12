package daybreak_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/audit"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"go.rtnl.ai/ulid"
)

var (
	// The cursor of the last sync and the Last-Modified time of the next sync.
	cursor       = time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	lastModified = time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)

	errDatabase = errors.New("database is locked")
)

func TestSyncTask(t *testing.T) {
	t.Run("Full", func(t *testing.T) {
		// Without a cursor the sync requests the full dataset.
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{})

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected the full sync to succeed")
		require.Equal(t, []time.Time{{}}, client.syncs, "expected the full dataset to be requested without If-Modified-Since")
		require.Equal(t, []string{"ListCompanies", "ListContacts"}, client.lists, "expected every company and contact to be fetched")

		db.requireTxns(2)
		require.True(t, db.txns[0].readOnly(), "expected the sync state to be read in a read-only transaction")
		db.requireApplied(1, state)
		requireSuccess(t, state)
	})

	t.Run("Incremental", func(t *testing.T) {
		// With a cursor the sync requests the changes since the cursor.
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{Cursor: sql.NullTime{Time: cursor, Valid: true}})

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected the incremental sync to succeed")
		require.Equal(t, []time.Time{cursor}, client.syncs, "expected the changes since the cursor to be requested")
		require.Empty(t, client.lists, "expected the full dataset not to be fetched")

		db.requireTxns(2)
		db.requireApplied(1, state)
		requireSuccess(t, state)
	})

	t.Run("ResetsLastResult", func(t *testing.T) {
		// The result of the last sync is replaced by the result of this sync.
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{
			Cursor:   sql.NullTime{Time: cursor, Valid: true},
			Started:  sql.NullTime{Time: cursor.Add(-time.Minute), Valid: true},
			Finished: sql.NullTime{Time: cursor, Valid: true},
			Result:   models.SyncResultFailed,
			Error:    "daybreak is down",
			Inserted: 1, Updated: 2, Deleted: 3, Skipped: 4,
		})

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected the sync to succeed")
		requireSuccess(t, state)
		require.True(t, state.Started.Time.After(cursor), "expected the start time of this sync")
		require.Zero(t, state.Inserted+state.Updated+state.Deleted+state.Skipped, "expected the counts of the last sync to be reset")
	})

	t.Run("NotModified", func(t *testing.T) {
		// Nothing is applied, but the sync is recorded and the cursor is kept.
		client := &syncClient{err: daybreak.ErrNotModified}
		db := newSyncStore(t, models.DaybreakSync{Cursor: sql.NullTime{Time: cursor, Valid: true}})

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected no error if daybreak has not changed")

		db.requireTxns(2)
		db.requireApplied(1, state)
		require.Equal(t, models.SyncResultNotModified, state.Result, "expected the sync to be recorded as not modified")
		require.Empty(t, state.Error, "expected no error message")
		require.Equal(t, cursor, state.Cursor.Time, "expected the cursor to be kept")
		require.True(t, state.Started.Valid && state.Finished.Valid, "expected the start and finish times to be recorded")
	})

	t.Run("Actor", func(t *testing.T) {
		// Changes are recorded in the audit log as made by the system.
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{})

		_, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected the sync to succeed")

		for i, tx := range db.txns {
			actorType, ok := audit.ActorType(tx.ctx)
			require.True(t, ok, "expected an actor on the context of transaction %d", i)
			require.Equal(t, enum.ActorSystem, actorType, "expected the system actor on the context of transaction %d", i)

			actorID, ok := audit.ActorID(tx.ctx)
			require.True(t, ok && len(actorID) > 0, "expected an actor id on the context of transaction %d", i)
		}
	})
}

func TestSyncTaskErrors(t *testing.T) {
	t.Run("Daybreak", func(t *testing.T) {
		// The sync is recorded with the error and the cursor is kept.
		tests := []struct {
			name    string
			err     error
			result  string
			license bool
		}{
			{"Unauthorized", &daybreak.StatusError{StatusCode: 401, Message: "you do not have permission to access this resource"}, models.SyncResultUnauthorized, true},
			{"Forbidden", &daybreak.StatusError{StatusCode: 403, Message: "license expired"}, models.SyncResultForbidden, true},
			{"Unavailable", &daybreak.StatusError{StatusCode: 503, Message: "Service Unavailable"}, models.SyncResultFailed, false},
			{"InvalidRequest", &daybreak.StatusError{StatusCode: 400, Message: "invalid request timestamp"}, models.SyncResultFailed, false},
			{"InvalidSignature", daybreak.ErrInvalidSignature, models.SyncResultFailed, false},
			{"Network", &url.Error{Op: "Get", URL: "https://daybreaks.directory/v1/sync", Err: errors.New("connection refused")}, models.SyncResultFailed, false},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				client := &syncClient{err: tc.err}
				db := newSyncStore(t, models.DaybreakSync{Cursor: sql.NullTime{Time: cursor, Valid: true}})

				state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
				require.ErrorIs(t, err, tc.err, "expected the daybreak error to be returned")
				require.Equal(t, tc.license, daybreak.LicenseError(err), "expected only 401 and 403 to be license errors")

				db.requireTxns(2)
				db.requireApplied(1, state)
				requireFailed(t, state, tc.result, tc.err)
			})
		}
	})

	t.Run("FetchFails", func(t *testing.T) {
		// A full sync that cannot fetch the dataset is recorded without a cursor.
		tests := []struct {
			method string
			err    error
			result string
		}{
			{"ListCompanies", &daybreak.StatusError{StatusCode: 403, Message: "license expired"}, models.SyncResultForbidden},
			{"ListContacts", &url.Error{Op: "Get", URL: "https://daybreaks.directory/v1/contacts", Err: errors.New("connection reset")}, models.SyncResultFailed},
		}

		for _, tc := range tests {
			t.Run(tc.method, func(t *testing.T) {
				client := &syncClient{lastModified: lastModified, listFails: tc.method, listErr: tc.err}
				db := newSyncStore(t, models.DaybreakSync{})

				state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
				require.ErrorIs(t, err, tc.err, "expected the fetch error to be returned")

				db.requireTxns(2)
				db.requireApplied(1, state)
				require.Equal(t, tc.result, state.Result, "expected the result of the failed sync")
				require.False(t, state.Cursor.Valid, "expected no cursor if the full sync fails")
			})
		}
	})

	t.Run("StateUnreadable", func(t *testing.T) {
		// Daybreak is not called if the sync cannot be recorded.
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{})
		db.setup = func(n int, tx *mock.Tx) {
			tx.OnRetrieveDaybreakSync = func() (*models.DaybreakSync, error) { return nil, errDatabase }
		}

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.ErrorIs(t, err, errDatabase, "expected the database error to be returned")
		require.Nil(t, state, "expected no sync state")
		require.Empty(t, client.syncs, "expected daybreak not to be called")
		db.requireTxns(1)
	})

	t.Run("ApplyFails", func(t *testing.T) {
		// The changes are rolled back, then the failure is recorded with the old cursor.
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{Cursor: sql.NullTime{Time: cursor, Valid: true}})
		db.setup = func(n int, tx *mock.Tx) {
			if n == 1 {
				tx.OnUpdateDaybreakSync = func(*models.DaybreakSync) error { return errDatabase }
			}
		}

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.ErrorIs(t, err, errDatabase, "expected the database error to be returned")

		db.requireTxns(3)
		require.False(t, db.txns[1].committed, "expected the changes not to be committed")
		db.requireApplied(2, state)
		requireFailed(t, state, models.SyncResultFailed, errDatabase)
	})

	t.Run("CommitFails", func(t *testing.T) {
		client := &syncClient{lastModified: lastModified}
		db := newSyncStore(t, models.DaybreakSync{Cursor: sql.NullTime{Time: cursor, Valid: true}})
		db.failCommit = 1

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.ErrorIs(t, err, errDatabase, "expected the commit error to be returned")

		db.requireTxns(3)
		require.False(t, db.txns[1].committed, "expected the changes not to be committed")
		db.requireApplied(2, state)
		requireFailed(t, state, models.SyncResultFailed, errDatabase)
	})

	t.Run("RecordFails", func(t *testing.T) {
		// If the failure cannot be recorded, the sync error is still returned.
		client := &syncClient{err: &daybreak.StatusError{StatusCode: 500, Message: "Internal Server Error"}}
		db := newSyncStore(t, models.DaybreakSync{Cursor: sql.NullTime{Time: cursor, Valid: true}})
		db.setup = func(n int, tx *mock.Tx) {
			if n == 1 {
				tx.OnUpdateDaybreakSync = func(*models.DaybreakSync) error { return errDatabase }
			}
		}

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.ErrorIs(t, err, client.err, "expected the daybreak error to be returned")
		require.NotErrorIs(t, err, errDatabase, "expected the record error to be logged, not returned")
		require.Equal(t, models.SyncResultFailed, state.Result, "expected the failed state to be returned")
		require.Equal(t, cursor, db.state.Cursor.Time, "expected the stored cursor to be kept")
	})
}

func TestLicenseError(t *testing.T) {
	require.True(t, daybreak.LicenseError(daybreak.ErrUnauthorized), "expected 401 to be a license error")
	require.True(t, daybreak.LicenseError(daybreak.ErrForbidden), "expected 403 to be a license error")
	require.False(t, daybreak.LicenseError(daybreak.ErrNotFound), "expected 404 not to be a license error")
	require.False(t, daybreak.LicenseError(nil), "expected no error not to be a license error")
}

//===========================================================================
// Helpers
//===========================================================================

func requireSuccess(t *testing.T, state *models.DaybreakSync) {
	t.Helper()
	require.Equal(t, models.SyncResultSuccess, state.Result, "expected the sync to be recorded as successful")
	require.Empty(t, state.Error, "expected no error message")
	require.True(t, state.Cursor.Valid, "expected a cursor after a successful sync")
	require.Equal(t, lastModified, state.Cursor.Time, "expected the cursor to be the Last-Modified time from daybreak")
	require.True(t, state.Started.Valid && state.Finished.Valid, "expected the start and finish times to be recorded")
	require.False(t, state.Finished.Time.Before(state.Started.Time), "expected the sync to finish after it started")
}

func requireFailed(t *testing.T, state *models.DaybreakSync, result string, err error) {
	t.Helper()
	require.Equal(t, result, state.Result, "expected the result of the failed sync")
	require.Equal(t, err.Error(), state.Error, "expected the error message to be recorded")
	require.Equal(t, cursor, state.Cursor.Time, "expected the cursor to be kept after a failed sync")
	require.True(t, state.Started.Valid && state.Finished.Valid, "expected the start and finish times to be recorded")
	require.Zero(t, state.Inserted+state.Updated+state.Deleted+state.Skipped, "expected no counts for a failed sync")
}

// syncClient is a fake Daybreak client that returns a fixed sync reply or error and
// records the If-Modified-Since time of each sync. The full dataset is returned by
// the list methods. The other methods are not used.
type syncClient struct {
	daybreak.Client
	lastModified time.Time
	err          error
	syncs        []time.Time
	companies    []*daybreak.Company
	contacts     []*daybreak.Contact
	listErr      error // returned by the list method named by listFails
	listFails    string
	lists        []string             // the list and retrieve methods that were called
	reply        *daybreak.SyncReply  // the sync reply, if not set an empty reply is returned
	notFound     map[uuid.UUID]string // the company that the named method does not find
	fetchErr     map[string]error     // the error returned by the named fetch method
}

func (c *syncClient) Sync(_ context.Context, ifModifiedSince time.Time) (*daybreak.SyncReply, time.Time, error) {
	c.syncs = append(c.syncs, ifModifiedSince)
	if c.err != nil {
		return nil, time.Time{}, c.err
	}
	if c.reply != nil {
		return c.reply, c.lastModified, nil
	}
	return &daybreak.SyncReply{LastModified: c.lastModified}, c.lastModified, nil
}

func (c *syncClient) RetrieveCompany(_ context.Context, id uuid.UUID) (*daybreak.Company, error) {
	c.lists = append(c.lists, "RetrieveCompany")
	if err := c.fetchError("RetrieveCompany", id); err != nil {
		return nil, err
	}

	for _, company := range c.companies {
		if company.ID == id {
			return company, nil
		}
	}
	return nil, daybreak.ErrNotFound
}

func (c *syncClient) ListCompanyContacts(_ context.Context, id uuid.UUID) ([]*daybreak.Contact, error) {
	c.lists = append(c.lists, "ListCompanyContacts")
	if err := c.fetchError("ListCompanyContacts", id); err != nil {
		return nil, err
	}

	contacts := make([]*daybreak.Contact, 0)
	for _, contact := range c.contacts {
		if contact.CompanyID == id {
			contacts = append(contacts, contact)
		}
	}
	return contacts, nil
}

func (c *syncClient) fetchError(method string, id uuid.UUID) error {
	if c.notFound[id] == method {
		return &daybreak.StatusError{StatusCode: 404, Message: "not found"}
	}
	return c.fetchErr[method]
}

func (c *syncClient) ListCompanies(context.Context) ([]*daybreak.Company, error) {
	c.lists = append(c.lists, "ListCompanies")
	if c.listFails == "ListCompanies" {
		return nil, c.listErr
	}
	return c.companies, nil
}

func (c *syncClient) ListContacts(context.Context) ([]*daybreak.Contact, error) {
	c.lists = append(c.lists, "ListContacts")
	if c.listFails == "ListContacts" {
		return nil, c.listErr
	}
	return c.contacts, nil
}

// syncStore is a mock store that begins a new mock transaction for every call to
// Begin and stores the sync state when a transaction that updated it is committed.
type syncStore struct {
	*mock.Store
	t          *testing.T
	base       *mock.Store
	state      models.DaybreakSync      // the committed sync state
	txns       []*syncTx                // the transactions in the order they were begun
	setup      func(n int, tx *mock.Tx) // overrides the callbacks of the nth transaction
	failCommit int                      // the index of a transaction whose commit fails (-1 for none)
}

type syncTx struct {
	*mock.Tx
	ctx       context.Context
	opts      *sql.TxOptions
	updated   *models.DaybreakSync
	committed bool
}

func (tx *syncTx) readOnly() bool {
	return tx.opts != nil && tx.opts.ReadOnly
}

func newSyncStore(t *testing.T, state models.DaybreakSync) *syncStore {
	db, err := mock.Open(nil)
	require.NoError(t, err, "could not open mock store")

	base, err := mock.Open(nil)
	require.NoError(t, err, "could not open mock store for transactions")

	s := &syncStore{Store: db, t: t, base: base, state: state, failCommit: -1}
	db.OnBegin = s.begin
	return s
}

func (s *syncStore) begin(ctx context.Context, opts *sql.TxOptions) (txn.Txn, error) {
	t, err := s.base.Begin(ctx, opts)
	require.NoError(s.t, err, "could not begin mock transaction")

	n := len(s.txns)
	tx := &syncTx{Tx: t.(*mock.Tx), ctx: ctx, opts: opts}
	s.txns = append(s.txns, tx)

	tx.OnRetrieveDaybreakSync = func() (*models.DaybreakSync, error) {
		state := s.state
		return &state, nil
	}
	tx.OnUpdateDaybreakSync = func(in *models.DaybreakSync) error {
		state := *in
		tx.updated = &state
		return nil
	}
	tx.OnListDaybreakOverrides = func() ([]*models.DaybreakOverride, error) {
		return nil, nil
	}
	tx.OnListDaybreakCounterparties = func() (map[uuid.UUID]ulid.ULID, error) {
		return nil, nil
	}
	tx.OnListDaybreakContacts = func() (map[uuid.UUID]ulid.ULID, error) {
		return nil, nil
	}
	tx.OnCommit = func() error {
		if n == s.failCommit {
			return errDatabase
		}
		require.False(s.t, tx.committed, "expected transaction %d to be committed only once", n)
		tx.committed = true
		if tx.updated != nil {
			s.state = *tx.updated
		}
		return nil
	}

	if s.setup != nil {
		s.setup(n, tx.Tx)
	}
	return tx, nil
}

// Require that the expected number of transactions were begun.
func (s *syncStore) requireTxns(expected int) {
	s.t.Helper()
	require.Len(s.t, s.txns, expected, "expected %d transactions", expected)
}

// Require that the nth transaction committed the returned sync state and that it is
// the stored state.
func (s *syncStore) requireApplied(n int, state *models.DaybreakSync) {
	s.t.Helper()
	tx := s.txns[n]
	require.False(s.t, tx.readOnly(), "expected the sync state to be updated in a writable transaction")
	require.True(s.t, tx.committed, "expected transaction %d to be committed", n)
	require.NotNil(s.t, tx.updated, "expected transaction %d to update the sync state", n)
	require.Equal(s.t, *state, *tx.updated, "expected the returned state to be the state saved by transaction %d", n)
	require.Equal(s.t, *state, s.state, "expected the returned state to be stored")
}
