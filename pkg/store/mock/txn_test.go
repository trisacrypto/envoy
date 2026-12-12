package mock_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"go.rtnl.ai/ulid"
)

//==========================================================================
// Helpers
//==========================================================================

// Setup a mock transaction for tests.
func setupTxn(store *mock.Store, opts *sql.TxOptions) *mock.Tx {
	if tx, err := store.Begin(context.Background(), opts); err != nil {
		panic("Error when setting up the mock transaction")
	} else {
		return tx.(*mock.Tx)
	}
}

//==========================================================================
// Tests
//==========================================================================

func TestTxnBegin(t *testing.T) {
	t.Run("Success_StoreRW_TxnRW", func(t *testing.T) {
		// setup
		store := setupStore()

		// test
		ctx := context.Background()
		tx, err := store.Begin(ctx, &sql.TxOptions{ReadOnly: false})
		require.NoError(t, err, "error when calling Begin")
		require.NotNil(t, tx, "tx is nil")
	})

	t.Run("Success_StoreRO_TxnRO", func(t *testing.T) {
		// setup
		store := setupReadOnlyStore()

		// test
		ctx := context.Background()
		tx, err := store.Begin(ctx, &sql.TxOptions{ReadOnly: true})
		require.NoError(t, err, "error when calling Begin")
		require.NotNil(t, tx, "tx is nil")
	})

	t.Run("Success_StoreRW_TxnRO", func(t *testing.T) {
		// setup
		store := setupStore()

		// test
		ctx := context.Background()
		tx, err := store.Begin(ctx, &sql.TxOptions{ReadOnly: true})
		require.NoError(t, err, "error when calling Begin")
		require.NotNil(t, tx, "tx is nil")
	})

	t.Run("Fail_StoreRO_TxnRW", func(t *testing.T) {
		// setup
		store := setupReadOnlyStore()

		// test
		ctx := context.Background()
		tx, err := store.Begin(ctx, &sql.TxOptions{ReadOnly: false})
		require.Error(t, err, "no error when calling Begin")
		require.Equal(t, errors.ErrReadOnly, err, "expected error ErrReadOnly")
		require.Nil(t, tx, "tx is not nil")
	})

}

// NOTE: these tests are pretty much the EXACT SAME as the tests in `prepared_test.go`,
// except these use Txn. They both share the same Commit/Rollback logic and the
// same mock helper functions that we want to test here. As long as we test the
// logic in Commit/Rollback and the helpers, then the rest of this code should
// be fine as it's all just boilerplate.

func TestTxnReset(t *testing.T) {
	// setup
	store := setupStore()
	tx := setupTxn(store, nil)
	tx.OnCommit = func() error { return errors.ErrInternal }

	// test
	// 1: this is to ensure a callback is set and working before reset
	err := tx.Commit()
	require.Error(t, err, "no error when calling Commit")
	require.Equal(t, errors.ErrInternal, err, "expected the error ErrInternal")
	tx.AssertNoCommit(t)
	tx.AssertCalls(t, "Commit", 1)

	// 2: do a rollback before reset
	err = tx.Rollback()
	require.NoError(t, err, "error when calling Rollback")
	tx.AssertRollback(t)
	tx.AssertCalls(t, "Rollback", 1)

	// 3: reset and ensure the commit/rollback and counters get reset
	tx.Reset()
	tx.AssertNoCommit(t)
	tx.AssertCalls(t, "Commit", 0)
	tx.AssertNoRollback(t)
	tx.AssertCalls(t, "Rollback", 0)

	// 4: ensure no error is returned, which means the callbacks were reset
	err = tx.Commit()
	require.NoError(t, err, "error when calling Commit")
	tx.AssertCommit(t)
	tx.AssertCalls(t, "Commit", 1)
}

func TestTxnCommit(t *testing.T) {

	t.Run("Success", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		err := tx.Commit()
		require.NoError(t, err, "Error when calling Commit")
		tx.AssertCommit(t)
	})

	t.Run("DoubleCall", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		err := tx.Commit()
		require.NoError(t, err, "Error when calling Commit")
		tx.AssertCommit(t)
		err = tx.Commit()
		require.Error(t, err, "No error returned when double-calling Commit")
	})

	t.Run("CalledRollbackFirst", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		err := tx.Rollback()
		require.NoError(t, err, "Error when calling Rollback")
		tx.AssertRollback(t)
		err = tx.Commit()
		require.Error(t, err, "No error returned when calling Rollback and then Commit")
		require.Equal(t, sql.ErrTxDone, err, "Expected an ErrTxDone")

	})

	t.Run("WithErrorCallback", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		tx.OnCommit = func() error { return errors.ErrInternal }
		err := tx.Commit()
		require.Error(t, err, "No error returned when calling Commit with an error callback")
		require.Equal(t, errors.ErrInternal, err, "Expected an ErrInternal")
	})
}

func TestTxnRollback(t *testing.T) {

	t.Run("Success", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		err := tx.Rollback()
		require.NoError(t, err, "Error when calling Rollback")
		tx.AssertRollback(t)
	})

	t.Run("DoubleCall", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		err := tx.Rollback()
		require.NoError(t, err, "Error when calling Rollback")
		tx.AssertRollback(t)
		err = tx.Rollback()
		require.Error(t, err, "No error returned when double-calling Rollback")
	})

	t.Run("CalledCommitFirst", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		err := tx.Commit()
		require.NoError(t, err, "Error when calling Commit")
		tx.AssertCommit(t)
		err = tx.Rollback()
		require.Error(t, err, "No error returned when calling Commit and then Rollback")
		require.Equal(t, sql.ErrTxDone, err, "Expected an ErrTxDone")

	})

	t.Run("WithErrorCallback", func(t *testing.T) {
		// setup
		store := setupStore()
		tx := setupTxn(store, nil)

		// test
		tx.OnRollback = func() error { return errors.ErrInternal }
		err := tx.Rollback()
		require.Error(t, err, "No error returned when calling Rollback with an error callback")
		require.Equal(t, errors.ErrInternal, err, "Expected an ErrInternal")
	})
}

func TestTxnDaybreakSync(t *testing.T) {
	// Each Daybreak sync method with whether it writes to the database, a callback that
	// records that it was called, and a call of the method on the transaction.
	type method struct {
		name     string
		writable bool
		setup    func(tx *mock.Tx, called *bool)
		call     func(tx *mock.Tx) error
	}

	methods := []method{
		{
			"RetrieveDaybreakSync", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnRetrieveDaybreakSync = func() (*models.DaybreakSync, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.RetrieveDaybreakSync(); return err },
		},
		{
			"UpdateDaybreakSync", true,
			func(tx *mock.Tx, called *bool) {
				tx.OnUpdateDaybreakSync = func(*models.DaybreakSync) error { *called = true; return nil }
			},
			func(tx *mock.Tx) error { return tx.UpdateDaybreakSync(&models.DaybreakSync{}) },
		},
		{
			"ListDaybreakCounterparties", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnListDaybreakCounterparties = func() (map[uuid.UUID]ulid.ULID, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.ListDaybreakCounterparties(); return err },
		},
		{
			"RetrieveDaybreakCounterparty", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnRetrieveDaybreakCounterparty = func(uuid.UUID) (*models.Counterparty, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.RetrieveDaybreakCounterparty(uuid.New()); return err },
		},
		{
			"ConvertDaybreakCounterparty", true,
			func(tx *mock.Tx, called *bool) {
				tx.OnConvertDaybreakCounterparty = func(ulid.ULID, *models.ComplianceAuditLog) error { *called = true; return nil }
			},
			func(tx *mock.Tx) error { return tx.ConvertDaybreakCounterparty(ulid.Make(), nil) },
		},
		{
			"DeleteDaybreak", true,
			func(tx *mock.Tx, called *bool) {
				tx.OnDeleteDaybreak = func(ulid.ULID, bool, *models.ComplianceAuditLog) error { *called = true; return nil }
			},
			func(tx *mock.Tx) error { return tx.DeleteDaybreak(ulid.Make(), false, nil) },
		},
		{
			"ListDaybreakContacts", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnListDaybreakContacts = func() (map[uuid.UUID]ulid.ULID, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.ListDaybreakContacts(); return err },
		},
		{
			"RetrieveDaybreakContact", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnRetrieveDaybreakContact = func(uuid.UUID) (*models.Contact, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.RetrieveDaybreakContact(uuid.New()); return err },
		},
		{
			"UpdateDaybreakContact", true,
			func(tx *mock.Tx, called *bool) {
				tx.OnUpdateDaybreakContact = func(*models.Contact, *models.ComplianceAuditLog) error { *called = true; return nil }
			},
			func(tx *mock.Tx) error { return tx.UpdateDaybreakContact(&models.Contact{}, nil) },
		},
		{
			"ListDaybreakOverrides", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnListDaybreakOverrides = func() ([]*models.DaybreakOverride, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.ListDaybreakOverrides(); return err },
		},
		{
			"RetrieveDaybreakOverride", false,
			func(tx *mock.Tx, called *bool) {
				tx.OnRetrieveDaybreakOverride = func(uuid.UUID) (*models.DaybreakOverride, error) { *called = true; return nil, nil }
			},
			func(tx *mock.Tx) error { _, err := tx.RetrieveDaybreakOverride(uuid.New()); return err },
		},
		{
			"CreateDaybreakOverride", true,
			func(tx *mock.Tx, called *bool) {
				tx.OnCreateDaybreakOverride = func(*models.DaybreakOverride) error { *called = true; return nil }
			},
			func(tx *mock.Tx) error { return tx.CreateDaybreakOverride(&models.DaybreakOverride{}) },
		},
		{
			"DeleteDaybreakOverride", true,
			func(tx *mock.Tx, called *bool) {
				tx.OnDeleteDaybreakOverride = func(uuid.UUID) error { *called = true; return nil }
			},
			func(tx *mock.Tx) error { return tx.DeleteDaybreakOverride(uuid.New()) },
		},
	}

	for _, m := range methods {
		t.Run(m.name, func(t *testing.T) {
			t.Run("Callback", func(t *testing.T) {
				tx := setupTxn(setupStore(), nil)
				var called bool
				m.setup(tx, &called)
				require.NoError(t, m.call(tx), "expected no error from the callback")
				require.True(t, called, "expected the callback to be called")
			})

			t.Run("ReadOnly", func(t *testing.T) {
				tx := setupTxn(setupStore(), &sql.TxOptions{ReadOnly: true})
				var called bool
				m.setup(tx, &called)

				err := m.call(tx)
				if m.writable {
					require.ErrorIs(t, err, errors.ErrReadOnly, "expected writes to fail in a read-only transaction")
					require.False(t, called, "expected the callback not to be called for a write in a read-only transaction")
				} else {
					require.NoError(t, err, "expected reads to succeed in a read-only transaction")
					require.True(t, called, "expected the callback to be called for a read in a read-only transaction")
				}
			})

			t.Run("TxDone", func(t *testing.T) {
				tx := setupTxn(setupStore(), nil)
				var called bool
				m.setup(tx, &called)
				require.NoError(t, tx.Commit(), "could not commit the transaction")
				require.ErrorIs(t, m.call(tx), sql.ErrTxDone, "expected an error after the transaction is committed")
				require.False(t, called, "expected the callback not to be called after the transaction is committed")
			})

			t.Run("NoCallback", func(t *testing.T) {
				tx := setupTxn(setupStore(), nil)
				require.Panics(t, func() { m.call(tx) }, "expected a panic if the callback is not set")
			})

			t.Run("Reset", func(t *testing.T) {
				tx := setupTxn(setupStore(), nil)
				var called bool
				m.setup(tx, &called)
				tx.Reset()
				require.Panics(t, func() { m.call(tx) }, "expected reset to clear the callback")
			})
		})
	}
}
