package daybreak_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
)

func TestFetchChanges(t *testing.T) {
	t.Run("Changed", func(t *testing.T) {
		// Each changed company is fetched with all of its contacts; deleted records are
		// taken from the sync reply.
		a, b, unchanged := newCompany("a.example"), newCompany("b.example"), newCompany("c.example")
		aOne, aTwo, bOne := newContact(a, "one@a.example", 0), newContact(a, "two@a.example", 0), newContact(b, "one@b.example", 0)
		deletedCompany, deletedContact := uuid.New(), uuid.New()

		client := &syncClient{
			companies: []*daybreak.Company{a, b, unchanged},
			contacts:  []*daybreak.Contact{aOne, aTwo, bOne, newContact(unchanged, "one@c.example", 0)},
		}
		reply := &daybreak.SyncReply{
			Companies:        changedIDs(a.ID, b.ID),
			Contacts:         changedIDs(aTwo.ID),
			DeletedCompanies: changedIDs(deletedCompany),
			DeletedContacts:  changedIDs(deletedContact),
		}

		changes, err := daybreak.FetchChanges(context.Background(), client, cursor, reply)
		require.NoError(t, err, "expected the changes to be fetched")
		require.False(t, changes.Full, "expected an incremental sync")
		require.Equal(t, []*daybreak.Company{a, b}, changes.Companies, "expected only the changed companies")
		require.Equal(t, []*daybreak.Contact{aOne, aTwo, bOne}, changes.Contacts, "expected all of the contacts of the changed companies")
		require.Equal(t, []uuid.UUID{deletedCompany}, changes.DeletedCompanies, "expected the deleted companies from the reply")
		require.Equal(t, []uuid.UUID{deletedContact}, changes.DeletedContacts, "expected the deleted contacts from the reply")
		require.Equal(t, []string{"RetrieveCompany", "ListCompanyContacts", "RetrieveCompany", "ListCompanyContacts"}, client.lists, "expected each changed company and its contacts to be fetched")
	})

	t.Run("NullLists", func(t *testing.T) {
		client := &syncClient{}
		changes, err := daybreak.FetchChanges(context.Background(), client, cursor, &daybreak.SyncReply{})
		require.NoError(t, err, "expected no error for an empty reply")
		require.False(t, changes.Full, "expected an incremental sync")
		require.Empty(t, changes.Companies, "expected no companies")
		require.Empty(t, changes.DeletedCompanies, "expected no deleted companies")
		require.Empty(t, client.lists, "expected nothing to be fetched")
	})

	t.Run("NotFound", func(t *testing.T) {
		// A company that is deleted during the sync is skipped.
		a, b, c := newCompany("a.example"), newCompany("b.example"), newCompany("c.example")
		client := &syncClient{
			companies: []*daybreak.Company{a, b, c},
			contacts:  []*daybreak.Contact{newContact(a, "one@a.example", 0), newContact(b, "one@b.example", 0), newContact(c, "one@c.example", 0)},
			notFound:  map[uuid.UUID]string{a.ID: "RetrieveCompany", b.ID: "ListCompanyContacts"},
		}

		changes, err := daybreak.FetchChanges(context.Background(), client, cursor, &daybreak.SyncReply{Companies: changedIDs(a.ID, b.ID, c.ID)})
		require.NoError(t, err, "expected deleted companies not to stop the sync")
		require.Equal(t, []*daybreak.Company{c}, changes.Companies, "expected the companies that were not found to be skipped")
		require.Len(t, changes.Contacts, 1, "expected only the contacts of the companies that were found")
	})

	t.Run("Errors", func(t *testing.T) {
		for _, method := range []string{"RetrieveCompany", "ListCompanyContacts"} {
			a := newCompany("a.example")
			fetchErr := &daybreak.StatusError{StatusCode: 503, Message: "Service Unavailable"}
			client := &syncClient{companies: []*daybreak.Company{a}, fetchErr: map[string]error{method: fetchErr}}

			_, err := daybreak.FetchChanges(context.Background(), client, cursor, &daybreak.SyncReply{Companies: changedIDs(a.ID)})
			require.ErrorIs(t, err, fetchErr, "expected the error from %s to be returned", method)
		}
	})

	t.Run("Threshold", func(t *testing.T) {
		tests := []struct {
			changed int
			full    bool
		}{
			{64, false},
			{65, true},
		}

		for _, tc := range tests {
			t.Run(fmt.Sprintf("%d", tc.changed), func(t *testing.T) {
				client := &syncClient{}
				reply := &daybreak.SyncReply{}
				for i := 0; i < tc.changed; i++ {
					company := newCompany(fmt.Sprintf("%d.example", i))
					client.companies = append(client.companies, company)
					client.contacts = append(client.contacts, newContact(company, fmt.Sprintf("one@%d.example", i), 0))
					reply.Companies = append(reply.Companies, &daybreak.Modified{ID: company.ID, Modified: created})
				}

				changes, err := daybreak.FetchChanges(context.Background(), client, cursor, reply)
				require.NoError(t, err, "expected the changes to be fetched")
				require.Equal(t, tc.full, changes.Full, "expected the full dataset only above the threshold")
				require.Len(t, changes.Companies, tc.changed, "expected every changed company")

				if tc.full {
					require.Equal(t, []string{"ListCompanies", "ListContacts"}, client.lists, "expected the full dataset to be fetched in two requests")
				} else {
					require.Len(t, client.lists, 2*tc.changed, "expected each company and its contacts to be fetched")
				}
			})
		}
	})
}

func TestIncrementalSync(t *testing.T) {
	db := openStore(t)
	a, b := newCompany("a.example"), newCompany("b.example")
	aOne, bOne := newContact(a, "one@a.example", 0), newContact(b, "one@b.example", 0)
	client := &syncClient{
		lastModified: cursor,
		companies:    []*daybreak.Company{a, b},
		contacts:     []*daybreak.Contact{aOne, bOne},
	}

	// The first sync is a full sync.
	task := daybreak.NewSyncTask(client, db)
	_, err := task.Run(context.Background())
	require.NoError(t, err, "expected the full sync to succeed")
	before := retrieveDaybreak(t, db, b.ID)

	// Company a is renamed and has a new contact.
	a.Name = "Renamed VASP"
	aTwo := newContact(a, "two@a.example", time.Minute)
	client.contacts = append(client.contacts, aTwo)
	client.lastModified = lastModified
	client.reply = &daybreak.SyncReply{LastModified: lastModified, Companies: changedIDs(a.ID), Contacts: changedIDs(aTwo.ID)}
	client.lists = nil

	state, err := task.Run(context.Background())
	require.NoError(t, err, "expected the incremental sync to succeed")
	require.Equal(t, []time.Time{{}, cursor}, client.syncs, "expected the second sync to request the changes since the cursor")
	require.Equal(t, models.SyncResultSuccess, state.Result, "expected the sync to succeed")
	require.True(t, state.Cursor.Time.Equal(lastModified), "expected the cursor to advance")
	requireCounts(t, state, 1, 2, 0, 0)

	counterparty := retrieveDaybreak(t, db, a.ID)
	require.Equal(t, "Renamed VASP", counterparty.Name, "expected the changed company to be updated")
	contacts, _ := counterparty.Contacts()
	require.Len(t, contacts, 2, "expected the new contact to be inserted")

	after := retrieveDaybreak(t, db, b.ID)
	require.True(t, before.Modified.Equal(after.Modified), "expected the unchanged company not to be updated")

	inTx(t, db, func(tx txn.Txn) {
		stored, err := tx.RetrieveDaybreakSync()
		require.NoError(t, err, "expected the sync state to be stored")
		require.True(t, stored.Cursor.Time.Equal(lastModified), "expected the new cursor to be stored")
	})
}

// Returns the sync reply entries for the IDs.
func changedIDs(ids ...uuid.UUID) []*daybreak.Modified {
	out := make([]*daybreak.Modified, 0, len(ids))
	for _, id := range ids {
		out = append(out, &daybreak.Modified{ID: id, Modified: created})
	}
	return out
}
