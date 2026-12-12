package sqlite_test

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
	"github.com/trisacrypto/envoy/pkg/enum"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	db "github.com/trisacrypto/envoy/pkg/store/sqlite"
	"go.rtnl.ai/ulid"
)

// Daybreak fixtures: a Daybreak counterparty with two contacts that are not linked to
// Daybreak yet (as if created by daybreak:import), and a GDS counterparty with
// transactions.
var (
	daybreakCompanyID      = uuid.MustParse("67e4a151-6607-505f-a6ac-55426aa8a677")
	daybreakCounterpartyID = ulid.MustParse("01JXTQCDE6ZES5MPXNW7K19QVQ")
	daybreakContactID      = ulid.MustParse("01JXTW2Y53KRDB033ZT5P3B007")
	aliceCounterpartyID    = ulid.MustParse("01HWR5VWW8V7ZFFVJVBEC7AV8A")
	aliceTransactionID     = uuid.MustParse("c20a7cdf-5c23-4b44-b7cd-a29cd00761a3")
)

func (s *storeTestSuite) TestListDaybreak() {
	//TODO: do these tests with sc-31918
	s.T().SkipNow()
}

func (s *storeTestSuite) TestCreateDaybreak() {
	//TODO: do these tests with sc-31918
	s.T().SkipNow()
}

func (s *storeTestSuite) TestUpdateDaybreak() {
	//TODO: do these tests with sc-31918
	s.T().SkipNow()
}

func (s *storeTestSuite) TestDeleteDaybreak() {
	s.Run("NoTransactions", func() {
		require := s.Require()
		err := s.inTx(func(tx *db.Tx) error {
			return tx.DeleteDaybreak(daybreakCounterpartyID, false, &models.ComplianceAuditLog{})
		})
		require.NoError(err, "expected a daybreak counterparty without transactions to be deleted")

		_, err = s.store.RetrieveCounterparty(s.ActorContext(), daybreakCounterpartyID)
		require.ErrorIs(err, dberr.ErrNotFound, "expected the counterparty to be deleted")

		_, err = s.store.RetrieveContact(s.ActorContext(), daybreakContactID, daybreakCounterpartyID)
		require.ErrorIs(err, dberr.ErrNotFound, "expected the contacts of the counterparty to be deleted")
	})

	s.Run("HasTransactions", func() {
		require := s.Require()
		s.makeDaybreak(aliceCounterpartyID, uuid.New())

		err := s.inTx(func(tx *db.Tx) error {
			return tx.DeleteDaybreak(aliceCounterpartyID, false, &models.ComplianceAuditLog{})
		})
		require.ErrorIs(err, dberr.ErrDaybreakHasTxns, "expected a daybreak counterparty with transactions not to be deleted")

		_, err = s.store.RetrieveCounterparty(s.ActorContext(), aliceCounterpartyID)
		require.NoError(err, "expected the counterparty to be kept")
	})

	s.Run("NotDaybreak", func() {
		err := s.inTx(func(tx *db.Tx) error {
			return tx.DeleteDaybreak(aliceCounterpartyID, true, &models.ComplianceAuditLog{})
		})
		s.Require().ErrorIs(err, dberr.ErrNotFound, "expected only daybreak counterparties to be deleted")
	})
}

func (s *storeTestSuite) TestDaybreakSyncState() {
	s.Run("Empty", func() {
		require := s.Require()
		var state *models.DaybreakSync
		err := s.inTx(func(tx *db.Tx) (err error) {
			state, err = tx.RetrieveDaybreakSync()
			return err
		})
		require.NoError(err, "expected an empty state before the first sync")
		require.Equal(&models.DaybreakSync{}, state, "expected no cursor or results before the first sync")
	})

	s.Run("Update", func() {
		require := s.Require()
		cursor := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
		started := time.Now().Add(-time.Minute)

		first := &models.DaybreakSync{
			Cursor:   sql.NullTime{Time: cursor, Valid: true},
			Started:  sql.NullTime{Time: started, Valid: true},
			Finished: sql.NullTime{Time: started.Add(time.Second), Valid: true},
			Result:   models.SyncResultSuccess,
			Inserted: 1, Updated: 2, Deleted: 3, Skipped: 4,
		}
		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.UpdateDaybreakSync(first) }), "expected the first sync to be recorded")
		require.False(first.Modified.IsZero(), "expected the modified time to be set")

		var state *models.DaybreakSync
		require.NoError(s.inTx(func(tx *db.Tx) (err error) { state, err = tx.RetrieveDaybreakSync(); return err }), "expected the state to be retrieved")
		require.True(state.Cursor.Time.Equal(cursor), "expected the cursor to be stored")
		require.True(state.Started.Time.Equal(first.Started.Time), "expected the start time to be stored")
		require.True(state.Finished.Time.Equal(first.Finished.Time), "expected the finish time to be stored")
		require.Equal(models.SyncResultSuccess, state.Result, "expected the result to be stored")
		require.Equal([]int{1, 2, 3, 4}, []int{state.Inserted, state.Updated, state.Deleted, state.Skipped}, "expected the counts to be stored")

		// The next sync replaces the state of the last sync.
		second := &models.DaybreakSync{
			Cursor:  sql.NullTime{Time: cursor, Valid: true},
			Started: sql.NullTime{Time: time.Now(), Valid: true},
			Result:  models.SyncResultUnauthorized,
			Error:   "license rejected",
		}
		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.UpdateDaybreakSync(second) }), "expected the second sync to be recorded")
		require.NoError(s.inTx(func(tx *db.Tx) (err error) { state, err = tx.RetrieveDaybreakSync(); return err }), "expected the state to be retrieved")
		require.Equal(models.SyncResultUnauthorized, state.Result, "expected the result to be replaced")
		require.Equal("license rejected", state.Error, "expected the error to be replaced")
		require.False(state.Finished.Valid, "expected the finish time to be replaced")
		require.Zero(state.Inserted+state.Updated+state.Deleted+state.Skipped, "expected the counts to be replaced")

		var rows int
		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.QueryRow("SELECT count(*) FROM daybreak_sync").Scan(&rows) }), "could not count sync states")
		require.Equal(1, rows, "expected a single sync state")
	})
}

func (s *storeTestSuite) TestDaybreakCounterparties() {
	s.Run("List", func() {
		require := s.Require()

		// A daybreak counterparty with a directory id that is not a uuid is skipped.
		s.exec("UPDATE counterparties SET source='daybreak', registered_directory=:directory, directory_id='not-a-uuid' WHERE id=:id", sql.Named("directory", models.DaybreakDirectory), sql.Named("id", aliceCounterpartyID))

		var out map[uuid.UUID]ulid.ULID
		err := s.inTx(func(tx *db.Tx) (err error) { out, err = tx.ListDaybreakCounterparties(); return err })
		require.NoError(err, "expected the daybreak counterparties to be listed")
		require.Equal(map[uuid.UUID]ulid.ULID{daybreakCompanyID: daybreakCounterpartyID}, out, "expected only daybreak counterparties by company uuid")
	})

	s.Run("Retrieve", func() {
		require := s.Require()

		var counterparty *models.Counterparty
		err := s.inTx(func(tx *db.Tx) (err error) {
			counterparty, err = tx.RetrieveDaybreakCounterparty(daybreakCompanyID)
			return err
		})
		require.NoError(err, "expected the daybreak counterparty to be retrieved")
		require.Equal(daybreakCounterpartyID, counterparty.ID, "expected the counterparty of the company")

		contacts, err := counterparty.Contacts()
		require.NoError(err, "expected the contacts to be retrieved with the counterparty")
		require.Len(contacts, 2, "expected the contacts of the counterparty")
	})

	s.Run("RetrieveNotFound", func() {
		require := s.Require()

		// Alice is a GDS counterparty and its directory id is not a daybreak company.
		for _, companyID := range []uuid.UUID{uuid.New(), uuid.MustParse("83237113-db52-4b75-bea0-1c60d6662370")} {
			err := s.inTx(func(tx *db.Tx) error { _, err := tx.RetrieveDaybreakCounterparty(companyID); return err })
			require.ErrorIs(err, dberr.ErrNotFound, "expected only daybreak counterparties to be retrieved (%s)", companyID)
		}
	})

	s.Run("Convert", func() {
		require := s.Require()
		ctx := s.ActorContext()

		// Link a contact to daybreak so that converting the counterparty unlinks it.
		s.linkContact(daybreakContactID, daybreakCounterpartyID, uuid.New())

		err := s.inTx(func(tx *db.Tx) error {
			return tx.ConvertDaybreakCounterparty(daybreakCounterpartyID, &models.ComplianceAuditLog{})
		})
		require.NoError(err, "expected the daybreak counterparty to be converted")

		counterparty, err := s.store.RetrieveCounterparty(ctx, daybreakCounterpartyID)
		require.NoError(err, "expected the counterparty to be kept")
		require.Equal(enum.SourceUserEntry, counterparty.Source, "expected the counterparty to be a user record")
		require.False(counterparty.RegisteredDirectory.Valid, "expected the registered directory to be cleared")
		require.False(counterparty.DirectoryID.Valid, "expected the directory id to be cleared")
		require.Equal("Example Daybreak Counterparty", counterparty.Name, "expected the data of the counterparty to be kept")

		contacts, err := counterparty.Contacts()
		require.NoError(err, "expected the contacts to be retrieved")
		require.Len(contacts, 2, "expected the contacts to be kept")
		for _, contact := range contacts {
			require.False(contact.DaybreakID.Valid, "expected the contacts to be unlinked from daybreak")
		}

		s.AssertAuditLogCount(map[string]int{
			ActionResourceKey(enum.ActionUpdate, enum.ResourceContact):      1,
			ActionResourceKey(enum.ActionUpdate, enum.ResourceCounterparty): 1,
		})

		err = s.inTx(func(tx *db.Tx) error { _, err := tx.RetrieveDaybreakCounterparty(daybreakCompanyID); return err })
		require.ErrorIs(err, dberr.ErrNotFound, "expected the converted counterparty not to be a daybreak counterparty")
	})

	s.Run("ConvertKeepsTransactions", func() {
		require := s.Require()
		ctx := s.ActorContext()
		s.makeDaybreak(aliceCounterpartyID, uuid.New())

		err := s.inTx(func(tx *db.Tx) error {
			return tx.ConvertDaybreakCounterparty(aliceCounterpartyID, &models.ComplianceAuditLog{})
		})
		require.NoError(err, "expected the daybreak counterparty to be converted")

		var counterpartyID ulid.NullULID
		err = s.inTx(func(tx *db.Tx) error {
			return tx.QueryRow("SELECT counterparty_id FROM transactions WHERE id=:id", sql.Named("id", aliceTransactionID)).Scan(&counterpartyID)
		})
		require.NoError(err, "expected the transaction to be retrieved")
		require.Equal(ulid.NullULID{ULID: aliceCounterpartyID, Valid: true}, counterpartyID, "expected the transaction to still reference the counterparty")

		counterparty, err := s.store.RetrieveCounterparty(ctx, aliceCounterpartyID)
		require.NoError(err, "expected the counterparty to be kept")
		require.Equal(enum.SourceUserEntry, counterparty.Source, "expected the counterparty to be a user record")
	})

	s.Run("ConvertNotDaybreak", func() {
		err := s.inTx(func(tx *db.Tx) error {
			return tx.ConvertDaybreakCounterparty(aliceCounterpartyID, &models.ComplianceAuditLog{})
		})
		s.Require().ErrorIs(err, dberr.ErrNotFound, "expected only daybreak counterparties to be converted")
	})
}

func (s *storeTestSuite) TestDaybreakContacts() {
	s.Run("Link", func() {
		require := s.Require()
		daybreakID := uuid.New()
		s.linkContact(daybreakContactID, daybreakCounterpartyID, daybreakID)

		var contact *models.Contact
		err := s.inTx(func(tx *db.Tx) (err error) { contact, err = tx.RetrieveDaybreakContact(daybreakID); return err })
		require.NoError(err, "expected the contact to be retrieved by its daybreak id")
		require.Equal(daybreakContactID, contact.ID, "expected the linked contact")
		require.True(contact.IsPrimary, "expected the primary flag to be updated")
		require.Equal("Linked Contact", contact.Name, "expected the contact to be updated")

		var out map[uuid.UUID]ulid.ULID
		err = s.inTx(func(tx *db.Tx) (err error) { out, err = tx.ListDaybreakContacts(); return err })
		require.NoError(err, "expected the daybreak contacts to be listed")
		require.Equal(map[uuid.UUID]ulid.ULID{daybreakID: daybreakContactID}, out, "expected only linked contacts by daybreak uuid")

		s.AssertAuditLogCount(map[string]int{ActionResourceKey(enum.ActionUpdate, enum.ResourceContact): 1})
	})

	s.Run("Unlink", func() {
		require := s.Require()
		daybreakID := uuid.New()
		contact := s.linkContact(daybreakContactID, daybreakCounterpartyID, daybreakID)

		contact.DaybreakID = uuid.NullUUID{}
		contact.IsPrimary = false
		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.UpdateDaybreakContact(contact, &models.ComplianceAuditLog{}) }), "expected the contact to be updated")

		err := s.inTx(func(tx *db.Tx) error { _, err := tx.RetrieveDaybreakContact(daybreakID); return err })
		require.ErrorIs(err, dberr.ErrNotFound, "expected the contact to be unlinked from daybreak")
	})

	s.Run("UpdateErrors", func() {
		require := s.Require()
		tests := []struct {
			name    string
			contact *models.Contact
			err     error
		}{
			{"MissingID", &models.Contact{CounterpartyID: daybreakCounterpartyID}, dberr.ErrMissingID},
			{"MissingCounterparty", &models.Contact{Model: models.Model{ID: daybreakContactID}}, dberr.ErrMissingReference},
			{"WrongCounterparty", &models.Contact{Model: models.Model{ID: daybreakContactID}, CounterpartyID: aliceCounterpartyID, Email: "a@example.com"}, dberr.ErrNotFound},
		}

		for _, tc := range tests {
			err := s.inTx(func(tx *db.Tx) error { return tx.UpdateDaybreakContact(tc.contact, &models.ComplianceAuditLog{}) })
			require.ErrorIs(err, tc.err, "expected an error updating the contact (%s)", tc.name)
		}
	})

	s.Run("RetrieveNotFound", func() {
		err := s.inTx(func(tx *db.Tx) error { _, err := tx.RetrieveDaybreakContact(uuid.New()); return err })
		s.Require().ErrorIs(err, dberr.ErrNotFound, "expected unknown daybreak contacts not to be found")
	})
}

func (s *storeTestSuite) TestDaybreakOverrides() {
	s.Run("CreateAndDelete", func() {
		require := s.Require()
		companyID := uuid.New()

		override := &models.DaybreakOverride{DaybreakID: companyID, CounterpartyID: aliceCounterpartyID, Reason: models.OverrideConflict}
		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.CreateDaybreakOverride(override) }), "expected the override to be created")
		require.False(override.Created.IsZero(), "expected the created time to be set")

		var stored *models.DaybreakOverride
		err := s.inTx(func(tx *db.Tx) (err error) { stored, err = tx.RetrieveDaybreakOverride(companyID); return err })
		require.NoError(err, "expected the override to be retrieved")
		require.Equal(aliceCounterpartyID, stored.CounterpartyID, "expected the user record that replaces the company")
		require.Equal(models.OverrideConflict, stored.Reason, "expected the reason for the override")

		var overrides []*models.DaybreakOverride
		err = s.inTx(func(tx *db.Tx) (err error) { overrides, err = tx.ListDaybreakOverrides(); return err })
		require.NoError(err, "expected the overrides to be listed")
		require.Len(overrides, 1, "expected one override")
		require.Equal(companyID, overrides[0].DaybreakID, "expected the overridden company")

		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.DeleteDaybreakOverride(companyID) }), "expected the override to be deleted")
		err = s.inTx(func(tx *db.Tx) error { _, err := tx.RetrieveDaybreakOverride(companyID); return err })
		require.ErrorIs(err, dberr.ErrNotFound, "expected the override to be deleted")

		err = s.inTx(func(tx *db.Tx) error { return tx.DeleteDaybreakOverride(companyID) })
		require.ErrorIs(err, dberr.ErrNotFound, "expected an error deleting a missing override")
	})

	s.Run("Duplicate", func() {
		require := s.Require()
		override := &models.DaybreakOverride{DaybreakID: daybreakCompanyID, CounterpartyID: aliceCounterpartyID, Reason: models.OverrideCloned}
		require.NoError(s.inTx(func(tx *db.Tx) error { return tx.CreateDaybreakOverride(override) }), "expected the override to be created")

		duplicate := &models.DaybreakOverride{DaybreakID: daybreakCompanyID, CounterpartyID: daybreakCounterpartyID, Reason: models.OverrideConflict}
		err := s.inTx(func(tx *db.Tx) error { return tx.CreateDaybreakOverride(duplicate) })
		require.ErrorIs(err, dberr.ErrAlreadyExists, "expected a company to be overridden only once")
	})

	s.Run("MissingCounterparty", func() {
		override := &models.DaybreakOverride{DaybreakID: uuid.New(), Reason: models.OverrideCloned}
		err := s.inTx(func(tx *db.Tx) error { return tx.CreateDaybreakOverride(override) })
		s.Require().ErrorIs(err, dberr.ErrMissingReference, "expected an override to require a counterparty")
	})

	s.Run("ListEmpty", func() {
		require := s.Require()
		var overrides []*models.DaybreakOverride
		err := s.inTx(func(tx *db.Tx) (err error) { overrides, err = tx.ListDaybreakOverrides(); return err })
		require.NoError(err, "expected the overrides to be listed")
		require.Empty(overrides, "expected no overrides in the fixtures")
	})
}

//===========================================================================
// Helpers
//===========================================================================

// Run fn in a writable transaction with an actor for the audit log, committing the
// transaction if fn does not return an error.
func (s *storeTestSuite) inTx(fn func(tx *db.Tx) error) (err error) {
	var tx *db.Tx
	if tx, err = s.store.BeginTx(s.ActorContext(), nil); err != nil {
		return err
	}
	defer tx.Rollback()

	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Execute a statement to set up a test.
func (s *storeTestSuite) exec(query string, args ...any) {
	err := s.inTx(func(tx *db.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	})
	s.Require().NoError(err, "could not execute test setup statement")
}

// Make a fixture counterparty a daybreak counterparty for the company.
func (s *storeTestSuite) makeDaybreak(counterpartyID ulid.ULID, companyID uuid.UUID) {
	s.exec(
		"UPDATE counterparties SET source='daybreak', registered_directory=:directory, directory_id=:directoryID WHERE id=:id",
		sql.Named("directory", models.DaybreakDirectory),
		sql.Named("directoryID", companyID.String()),
		sql.Named("id", counterpartyID),
	)
}

// Link a fixture contact to a daybreak contact as the primary contact.
func (s *storeTestSuite) linkContact(contactID, counterpartyID ulid.ULID, daybreakID uuid.UUID) *models.Contact {
	require := s.Require()
	contact, err := s.store.RetrieveContact(context.Background(), contactID, counterpartyID)
	require.NoError(err, "could not retrieve the contact fixture")

	contact.Name = "Linked Contact"
	contact.IsPrimary = true
	contact.DaybreakID = uuid.NullUUID{UUID: daybreakID, Valid: true}
	require.NoError(s.inTx(func(tx *db.Tx) error { return tx.UpdateDaybreakContact(contact, &models.ComplianceAuditLog{}) }), "could not link the contact to daybreak")
	return contact
}
