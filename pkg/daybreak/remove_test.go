package daybreak_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/sqlite"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"go.rtnl.ai/ulid"
)

func TestRemoveCompanies(t *testing.T) {
	t.Run("Delete", func(t *testing.T) {
		db := openStore(t)
		a, b := newCompany("a.example"), newCompany("b.example")
		aContact := newContact(a, "one@a.example", 0)
		applyChanges(t, db, []*daybreak.Company{a, b}, []*daybreak.Contact{aContact, newContact(a, "two@a.example", time.Minute), newContact(b, "one@b.example", 0)})

		state := removeRecords(t, db, []uuid.UUID{a.ID}, nil)
		requireCounts(t, state, 0, 0, 1, 0)
		requireNoDaybreak(t, db, a.ID)
		retrieveDaybreak(t, db, b.ID)

		inTx(t, db, func(tx txn.Txn) {
			_, err := tx.RetrieveDaybreakContact(aContact.ID)
			require.Error(t, err, "expected the contacts of the company to be deleted")
		})
	})

	t.Run("HasTransactions", func(t *testing.T) {
		// A counterparty with transactions is converted into a user record in place.
		db := openStore(t)
		a := newCompany("a.example")
		aContact := newContact(a, "one@a.example", 0)
		applyChanges(t, db, []*daybreak.Company{a}, []*daybreak.Contact{aContact})
		counterpartyID := retrieveDaybreak(t, db, a.ID).ID
		createTransaction(t, db, counterpartyID)

		state := removeRecords(t, db, []uuid.UUID{a.ID}, nil)
		requireCounts(t, state, 0, 1, 0, 0)
		requireNoDaybreak(t, db, a.ID)

		counterparty, err := db.RetrieveCounterparty(context.Background(), counterpartyID)
		require.NoError(t, err, "expected the counterparty to be kept")
		require.Equal(t, enum.SourceUserEntry, counterparty.Source, "expected the counterparty to be converted into a user record")
		require.Equal(t, "mailto:one@a.example", counterparty.Endpoint, "expected the counterparty data to be kept")

		contacts, _ := counterparty.Contacts()
		require.Len(t, contacts, 1, "expected the contacts to be kept")
		require.False(t, contacts[0].DaybreakID.Valid, "expected the contacts to be unlinked from daybreak")

		// The contacts of the converted counterparty are not removed by later syncs.
		state = removeRecords(t, db, []uuid.UUID{a.ID}, []uuid.UUID{aContact.ID})
		requireCounts(t, state, 0, 0, 0, 0)

		counterparty, err = db.RetrieveCounterparty(context.Background(), counterpartyID)
		require.NoError(t, err, "expected the user record to be kept")
		contacts, _ = counterparty.Contacts()
		require.Len(t, contacts, 1, "expected the contacts of the user record to be kept")
	})

	t.Run("Overridden", func(t *testing.T) {
		// The override of a deleted company is deleted, but the user record is kept.
		db := openStore(t)
		user := createUserCounterparty(t, db, "user.example", "")
		company := newCompany("example.com")
		inTx(t, db, func(tx txn.Txn) {
			require.NoError(t, tx.CreateDaybreakOverride(&models.DaybreakOverride{DaybreakID: company.ID, CounterpartyID: user.ID, Reason: models.OverrideCloned}), "could not create override")
		})

		state := removeRecords(t, db, []uuid.UUID{company.ID}, nil)
		requireCounts(t, state, 0, 0, 0, 0)

		inTx(t, db, func(tx txn.Txn) {
			_, err := tx.RetrieveDaybreakOverride(company.ID)
			require.Error(t, err, "expected the override to be deleted")
		})

		_, err := db.RetrieveCounterparty(context.Background(), user.ID)
		require.NoError(t, err, "expected the user record to be kept")
	})

	t.Run("NotStored", func(t *testing.T) {
		// Removing records that are not stored is not an error so that a record can be
		// removed by a sync and listed as deleted again by the next sync.
		db := openStore(t)
		a := newCompany("a.example")
		applyChanges(t, db, []*daybreak.Company{a}, []*daybreak.Contact{newContact(a, "one@a.example", 0)})

		for i := 0; i < 2; i++ {
			state := removeRecords(t, db, []uuid.UUID{a.ID, uuid.New()}, []uuid.UUID{uuid.New()})
			requireCounts(t, state, 0, 0, 1-i, 0)
		}
	})
}

func TestRemoveContacts(t *testing.T) {
	t.Run("Endpoint", func(t *testing.T) {
		// The endpoint moves to the next contact when the endpoint contact is removed.
		db := openStore(t)
		a := newCompany("a.example")
		first, second := newContact(a, "first@a.example", 0), newContact(a, "second@a.example", time.Minute)
		applyChanges(t, db, []*daybreak.Company{a}, []*daybreak.Contact{first, second})

		state := removeRecords(t, db, nil, []uuid.UUID{first.ID})
		requireCounts(t, state, 0, 0, 1, 0)

		counterparty := retrieveDaybreak(t, db, a.ID)
		require.Equal(t, "mailto:second@a.example", counterparty.Endpoint, "expected the endpoint to be the next contact")
		contacts, _ := counterparty.Contacts()
		require.Len(t, contacts, 1, "expected the contact to be deleted")
	})

	t.Run("OtherContact", func(t *testing.T) {
		db := openStore(t)
		a := newCompany("a.example")
		first, second := newContact(a, "first@a.example", 0), newContact(a, "second@a.example", time.Minute)
		applyChanges(t, db, []*daybreak.Company{a}, []*daybreak.Contact{first, second})
		before := retrieveDaybreak(t, db, a.ID)

		state := removeRecords(t, db, nil, []uuid.UUID{second.ID})
		requireCounts(t, state, 0, 0, 1, 0)

		after := retrieveDaybreak(t, db, a.ID)
		require.Equal(t, "mailto:first@a.example", after.Endpoint, "expected the endpoint to be kept")
		require.True(t, before.Modified.Equal(after.Modified), "expected the counterparty not to be updated")
	})

	t.Run("LastContact", func(t *testing.T) {
		// A counterparty without contacts keeps its endpoint.
		db := openStore(t)
		a := newCompany("a.example")
		contact := newContact(a, "only@a.example", 0)
		applyChanges(t, db, []*daybreak.Company{a}, []*daybreak.Contact{contact})

		state := removeRecords(t, db, nil, []uuid.UUID{contact.ID})
		requireCounts(t, state, 0, 0, 1, 0)

		counterparty := retrieveDaybreak(t, db, a.ID)
		require.Equal(t, "mailto:only@a.example", counterparty.Endpoint, "expected the endpoint to be kept")
	})
}

func TestFullSyncRemoves(t *testing.T) {
	// A full sync removes the companies and contacts that are no longer in Daybreak.
	db := openStore(t)
	a, b := newCompany("a.example"), newCompany("b.example")
	kept, dropped := newContact(a, "kept@a.example", 0), newContact(a, "dropped@a.example", time.Minute)
	applyChanges(t, db, []*daybreak.Company{a, b}, []*daybreak.Contact{kept, dropped, newContact(b, "one@b.example", 0)})

	// Clear the cursor that was saved by applying the changes so that the sync is full.
	inTx(t, db, func(tx txn.Txn) {
		require.NoError(t, tx.UpdateDaybreakSync(&models.DaybreakSync{}), "could not clear the cursor")
	})

	client := &syncClient{lastModified: lastModified, companies: []*daybreak.Company{a}, contacts: []*daybreak.Contact{kept}}
	state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
	require.NoError(t, err, "expected the full sync to succeed")
	require.Equal(t, []time.Time{{}}, client.syncs, "expected a full sync")
	requireCounts(t, state, 0, 2, 2, 0)

	requireNoDaybreak(t, db, b.ID)
	contacts, _ := retrieveDaybreak(t, db, a.ID).Contacts()
	require.Len(t, contacts, 1, "expected the contact that is not in daybreak to be removed")
}

//===========================================================================
// Helpers
//===========================================================================

func removeRecords(t *testing.T, db store.Store, companies, contacts []uuid.UUID) *models.DaybreakSync {
	t.Helper()
	state, err := daybreak.RemoveRecords(context.Background(), db, companies, contacts)
	require.NoError(t, err, "expected the records to be removed")
	return state
}

// Create a transaction with the counterparty so that it cannot be deleted.
func createTransaction(t *testing.T, db store.Store, counterpartyID ulid.ULID) {
	t.Helper()
	tx, err := db.(*sqlite.Store).BeginTx(context.Background(), nil)
	require.NoError(t, err, "could not begin transaction")
	defer tx.Rollback()

	_, err = tx.Exec(
		"INSERT INTO transactions (id, source, status, counterparty, counterparty_id, virtual_asset, amount, created, modified) VALUES (:id, 'local', 'completed', 'Daybreak VASP', :counterpartyID, 'BTC', 0.1, :now, :now)",
		sql.Named("id", uuid.NewString()), sql.Named("counterpartyID", counterpartyID), sql.Named("now", time.Now()),
	)
	require.NoError(t, err, "could not create transaction")
	require.NoError(t, tx.Commit(), "could not commit transaction")
}
