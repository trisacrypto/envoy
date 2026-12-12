package daybreak_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
)

func TestFullSync(t *testing.T) {
	t.Run("FirstSync", func(t *testing.T) {
		// The first sync inserts the complete dataset and saves the cursor.
		db := openStore(t)
		a, b, empty := newCompany("a.example"), newCompany("b.example"), newCompany("empty.example")
		client := &syncClient{
			lastModified: lastModified,
			companies:    []*daybreak.Company{a, b, empty},
			contacts: []*daybreak.Contact{
				newContact(a, "one@a.example", 0),
				newContact(a, "two@a.example", time.Minute),
				newContact(b, "one@b.example", 0),
			},
		}

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected the full sync to succeed")
		requireSuccess(t, state)
		requireCounts(t, state, 5, 0, 0, 1)

		require.Equal(t, "mailto:one@a.example", retrieveDaybreak(t, db, a.ID).Endpoint, "expected company a to be inserted")
		require.Equal(t, "mailto:one@b.example", retrieveDaybreak(t, db, b.ID).Endpoint, "expected company b to be inserted")
		requireNoDaybreak(t, db, empty.ID)

		// The sync state is stored with the cursor for the next sync.
		inTx(t, db, func(tx txn.Txn) {
			stored, err := tx.RetrieveDaybreakSync()
			require.NoError(t, err, "expected the sync state to be stored")
			require.True(t, stored.Cursor.Time.Equal(lastModified), "expected the cursor to be stored")
			require.Equal(t, models.SyncResultSuccess, stored.Result, "expected the result to be stored")
		})
	})

	t.Run("ContactWithoutCompany", func(t *testing.T) {
		// A contact whose company was deleted between the list requests is not synced.
		db := openStore(t)
		a, deleted := newCompany("a.example"), newCompany("deleted.example")
		client := &syncClient{
			lastModified: lastModified,
			companies:    []*daybreak.Company{a},
			contacts:     []*daybreak.Contact{newContact(a, "one@a.example", 0), newContact(deleted, "one@deleted.example", 0)},
		}

		state, err := daybreak.NewSyncTask(client, db).Run(context.Background())
		require.NoError(t, err, "expected the full sync to succeed")
		requireCounts(t, state, 2, 0, 0, 0)
		requireNoDaybreak(t, db, deleted.ID)
	})

	t.Run("Missing", func(t *testing.T) {
		// Local records that are not in the complete dataset are removed.
		db := openStore(t)
		a, b := newCompany("a.example"), newCompany("b.example")
		kept, dropped := newContact(a, "kept@a.example", 0), newContact(a, "dropped@a.example", time.Minute)
		bContact := newContact(b, "one@b.example", 0)
		applyChanges(t, db, []*daybreak.Company{a, b}, []*daybreak.Contact{kept, dropped, bContact})

		// Company b and the second contact of company a were deleted from Daybreak; a
		// new company was added.
		c := newCompany("c.example")
		cContact := newContact(c, "one@c.example", 0)
		companies, contacts, err := daybreak.Missing(context.Background(), db, []*daybreak.Company{a, c}, []*daybreak.Contact{kept, cContact})
		require.NoError(t, err, "expected the missing records to be found")
		require.ElementsMatch(t, []uuid.UUID{b.ID}, companies, "expected the companies that are not in daybreak")
		require.ElementsMatch(t, []uuid.UUID{dropped.ID, bContact.ID}, contacts, "expected the contacts that are not in daybreak")
	})

	t.Run("NothingMissing", func(t *testing.T) {
		db := openStore(t)
		a := newCompany("a.example")
		contact := newContact(a, "one@a.example", 0)
		applyChanges(t, db, []*daybreak.Company{a}, []*daybreak.Contact{contact})

		companies, contacts, err := daybreak.Missing(context.Background(), db, []*daybreak.Company{a}, []*daybreak.Contact{contact})
		require.NoError(t, err, "expected the missing records to be found")
		require.Empty(t, companies, "expected no missing companies")
		require.Empty(t, contacts, "expected no missing contacts")
	})

	t.Run("OverriddenNotMissing", func(t *testing.T) {
		// Overridden companies are user records, so they are never removed.
		db := openStore(t)
		user := createUserCounterparty(t, db, "user.example", "")
		company := newCompany("example.com")
		inTx(t, db, func(tx txn.Txn) {
			require.NoError(t, tx.CreateDaybreakOverride(&models.DaybreakOverride{DaybreakID: company.ID, CounterpartyID: user.ID, Reason: models.OverrideCloned}), "could not create override")
		})

		companies, contacts, err := daybreak.Missing(context.Background(), db, nil, nil)
		require.NoError(t, err, "expected the missing records to be found")
		require.Empty(t, companies, "expected overridden companies not to be removed")
		require.Empty(t, contacts, "expected the contacts of user records not to be removed")
	})
}
