package web_test

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	api "github.com/trisacrypto/envoy/pkg/web/api/v1"
	"go.rtnl.ai/ulid"
)

// Email address of a user that already exists in the mock database.
const existingUserEmail = "existing@example.com"

func onLookupRole(ctx context.Context, role string) (*models.Role, error) {
	switch role {
	case "admin", "Admin":
		return &models.Role{ID: 1, Title: "Admin"}, nil
	case "compliance", "Compliance":
		return &models.Role{ID: 2, Title: "Compliance"}, nil
	case "observer", "Observer":
		return &models.Role{ID: 3, Title: "Observer"}, nil
	default:
		return nil, dberr.ErrNotFound
	}
}

// Mimics the sqlite store, which returns ErrAlreadyExists on a unique email violation.
func onCreateUser(ctx context.Context, in *models.User, log *models.ComplianceAuditLog) error {
	if !in.ID.IsZero() {
		return dberr.ErrNoIDOnCreate
	}

	if in.Email == existingUserEmail {
		return dberr.ErrAlreadyExists
	}

	in.ID = ulid.MakeSecure()
	in.Created = time.Now()
	in.Modified = in.Created
	return nil
}

// Mimics the sqlite store, which returns ErrAlreadyExists on a unique email violation.
func onUpdateUser(ctx context.Context, in *models.User, log *models.ComplianceAuditLog) error {
	if in.Email == existingUserEmail {
		return dberr.ErrAlreadyExists
	}

	in.Modified = time.Now()
	return nil
}

func (w *webTestSuite) TestCreateUser() {
	require := w.Require()
	client := w.ClientWithPermissions([]string{"users:view", "users:manage"})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	w.Run("Success", func() {
		w.store.OnLookupRole = onLookupRole
		w.store.OnCreateUser = onCreateUser

		out, err := client.CreateUser(ctx, &api.User{Name: "Jane Doe", Email: "Jane.Doe@Example.com", Role: "compliance"})
		require.NoError(err, "expected user to be created")
		require.NotZero(out.ID, "expected created user to have an ID")
		require.Equal("jane.doe@example.com", out.Email, "expected created user email to be normalized")
		require.Equal("Compliance", out.Role, "expected created user to have the compliance role")
		require.NotEmpty(out.Password, "expected generated password to be returned on create")
	})

	w.Run("DuplicateEmail", func() {
		w.store.OnLookupRole = onLookupRole
		w.store.OnCreateUser = onCreateUser

		_, err := client.CreateUser(ctx, &api.User{Name: "Jane Doe", Email: "Existing@Example.com", Role: "compliance"})
		require.Error(err, "expected duplicate email to be rejected")
		require.Equal(http.StatusConflict, api.ErrorStatus(err), "expected a 409 conflict for a duplicate email")
		require.ErrorContains(err, "a user with this email address already exists", "expected a duplicate email error message")
	})
}

// Configures the mock store to return a single mock transaction from Begin so that
// tests can set transaction callbacks and assert on commit and rollback.
func (w *webTestSuite) mockTx() *mock.Tx {
	t, err := w.store.Begin(context.Background(), nil)
	w.Require().NoError(err, "could not create mock transaction")

	tx := t.(*mock.Tx)
	w.store.OnBegin = func(context.Context, *sql.TxOptions) (txn.Txn, error) {
		return tx, nil
	}
	return tx
}

func (w *webTestSuite) TestUpdateUser() {
	require := w.Require()
	client := w.ClientWithPermissions([]string{"users:view", "users:manage"})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// An existing user in the mock database to be updated by the tests.
	userID := ulid.MakeSecure()
	created := time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC)
	lastLogin := time.Date(2026, 11, 30, 9, 30, 0, 0, time.UTC)

	// Returns a mock transaction where the existing user can be retrieved and updated.
	setupTx := func() *mock.Tx {
		tx := w.mockTx()
		tx.OnRetrieveUser = func(emailOrUserID any) (*models.User, error) {
			if id, ok := emailOrUserID.(ulid.ULID); !ok || id != userID {
				return nil, dberr.ErrNotFound
			}

			user := &models.User{
				Model:     models.Model{ID: userID, Created: created, Modified: lastLogin},
				Name:      sql.NullString{String: "Jane Smith", Valid: true},
				Email:     "jane.smith@example.com",
				Password:  "$argon2id$derived-key",
				LastLogin: sql.NullTime{Time: lastLogin, Valid: true},
			}
			user.SetRole(&models.Role{ID: 2, Title: "Compliance"})
			return user, nil
		}
		tx.OnLookupRole = func(role string) (*models.Role, error) {
			return onLookupRole(ctx, role)
		}
		tx.OnUpdateUser = func(in *models.User, log *models.ComplianceAuditLog) error {
			return onUpdateUser(ctx, in, log)
		}
		return tx
	}

	w.Run("Success", func() {
		var updated *models.User
		tx := setupTx()
		tx.OnUpdateUser = func(in *models.User, log *models.ComplianceAuditLog) error {
			updated = in
			return onUpdateUser(ctx, in, log)
		}

		in := &api.User{ID: userID, Name: "Jane Doe", Email: "Jane.Doe@Example.com", Role: "observer"}
		out, err := client.UpdateUser(ctx, in)
		require.NoError(err, "expected user to be updated")

		// Check the fields that were updated
		require.Equal(userID, out.ID, "expected updated user to have the same ID")
		require.Equal("Jane Doe", out.Name, "expected updated user name to be changed")
		require.Equal("jane.doe@example.com", out.Email, "expected updated user email to be normalized")
		require.Equal("Observer", out.Role, "expected updated user to have the observer role")
		require.True(out.Modified.After(lastLogin), "expected modified timestamp to be updated")

		// Check the fields that should be preserved from the existing user
		require.True(created.Equal(out.Created), "expected created timestamp to be preserved in the response")
		require.NotNil(out.LastLogin, "expected last login to be included in the response")
		require.True(lastLogin.Equal(*out.LastLogin), "expected last login timestamp to be preserved in the response")
		require.Empty(out.Password, "expected password to never be returned on update")

		// Check what was passed to the store and that it was committed in one transaction
		require.NotNil(updated, "expected the transaction to be called to update the user")
		require.Equal(int64(3), updated.RoleID, "expected the observer role ID to be passed to the store")
		require.Equal("$argon2id$derived-key", updated.Password, "expected the existing password to be preserved on the model")
		tx.AssertCommit(w.T())
		w.store.AssertCalls(w.T(), "UpdateUser", 0)
	})

	w.Run("DuplicateEmail", func() {
		tx := setupTx()

		_, err := client.UpdateUser(ctx, &api.User{ID: userID, Name: "Jane Doe", Email: "EXISTING@example.com", Role: "observer"})
		require.Error(err, "expected duplicate email to be rejected")
		require.Equal(http.StatusConflict, api.ErrorStatus(err), "expected a 409 conflict for a duplicate email")
		require.ErrorContains(err, "a user with this email address already exists", "expected a duplicate email error message")
		tx.AssertRollback(w.T())
	})

	w.Run("UnknownRole", func() {
		tx := setupTx()

		_, err := client.UpdateUser(ctx, &api.User{ID: userID, Name: "Jane Doe", Email: "jane@example.com", Role: "superuser"})
		require.Error(err, "expected an unknown role to be rejected")
		require.Equal(http.StatusBadRequest, api.ErrorStatus(err), "expected a 400 for an unknown role")
		require.ErrorContains(err, "unknown role", "expected an unknown role error message")
		tx.AssertRollback(w.T())
	})

	w.Run("NotFound", func() {
		var updateCalled bool
		tx := setupTx()
		tx.OnUpdateUser = func(*models.User, *models.ComplianceAuditLog) error {
			updateCalled = true
			return nil
		}

		_, err := client.UpdateUser(ctx, &api.User{ID: ulid.MakeSecure(), Name: "Jane Doe", Email: "jane@example.com", Role: "observer"})
		require.Error(err, "expected update of a missing user to fail")
		require.Equal(http.StatusNotFound, api.ErrorStatus(err), "expected a 404 for a missing user")
		require.False(updateCalled, "expected the user not to be updated if it does not exist")
		tx.AssertRollback(w.T())
	})

	w.Run("DeletedBeforeUpdate", func() {
		tx := setupTx()
		tx.OnUpdateUser = func(*models.User, *models.ComplianceAuditLog) error {
			return dberr.ErrNotFound
		}

		_, err := client.UpdateUser(ctx, &api.User{ID: userID, Name: "Jane Doe", Email: "jane@example.com", Role: "observer"})
		require.Error(err, "expected update of a deleted user to fail")
		require.Equal(http.StatusNotFound, api.ErrorStatus(err), "expected a 404 if the user is deleted before the update")
		tx.AssertRollback(w.T())
	})

	w.Run("CommitFailed", func() {
		tx := setupTx()
		tx.OnCommit = func() error {
			return sql.ErrConnDone
		}

		_, err := client.UpdateUser(ctx, &api.User{ID: userID, Name: "Jane Doe", Email: "jane@example.com", Role: "observer"})
		require.Error(err, "expected a failed commit to return an error")
		require.Equal(http.StatusInternalServerError, api.ErrorStatus(err), "expected a 500 if the transaction cannot be committed")
	})
}
