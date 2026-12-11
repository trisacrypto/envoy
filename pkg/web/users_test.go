package web_test

import (
	"context"
	"net/http"
	"time"

	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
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

func (w *webTestSuite) TestUpdateUser() {
	require := w.Require()
	client := w.ClientWithPermissions([]string{"users:view", "users:manage"})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	w.Run("Success", func() {
		w.store.OnLookupRole = onLookupRole
		w.store.OnUpdateUser = onUpdateUser

		in := &api.User{ID: ulid.MakeSecure(), Name: "Jane Doe", Email: "Jane.Doe@Example.com", Role: "observer"}
		out, err := client.UpdateUser(ctx, in)
		require.NoError(err, "expected user to be updated")
		require.Equal(in.ID, out.ID, "expected updated user to have the same ID")
		require.Equal("jane.doe@example.com", out.Email, "expected updated user email to be normalized")
		require.Equal("Observer", out.Role, "expected updated user to have the observer role")
	})

	w.Run("DuplicateEmail", func() {
		w.store.OnLookupRole = onLookupRole
		w.store.OnUpdateUser = onUpdateUser

		_, err := client.UpdateUser(ctx, &api.User{ID: ulid.MakeSecure(), Name: "Jane Doe", Email: "EXISTING@example.com", Role: "observer"})
		require.Error(err, "expected duplicate email to be rejected")
		require.Equal(http.StatusConflict, api.ErrorStatus(err), "expected a 409 conflict for a duplicate email")
		require.ErrorContains(err, "a user with this email address already exists", "expected a duplicate email error message")
	})

	w.Run("NotFound", func() {
		w.store.OnLookupRole = onLookupRole
		w.store.OnUpdateUser = func(context.Context, *models.User, *models.ComplianceAuditLog) error {
			return dberr.ErrNotFound
		}

		_, err := client.UpdateUser(ctx, &api.User{ID: ulid.MakeSecure(), Name: "Jane Doe", Email: "jane@example.com", Role: "observer"})
		require.Error(err, "expected update of a missing user to fail")
		require.Equal(http.StatusNotFound, api.ErrorStatus(err), "expected a 404 for a missing user")
	})
}
