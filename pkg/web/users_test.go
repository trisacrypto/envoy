package web_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	dirapi "github.com/trisacrypto/directory/pkg/bff/api/v1"

	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	api "github.com/trisacrypto/envoy/pkg/web/api/v1"
	"github.com/trisacrypto/envoy/pkg/web/auth"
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

var (
	adminRole      = &models.Role{ID: 1, Title: "Admin"}
	complianceRole = &models.Role{ID: 2, Title: "Compliance"}
)

// Returns an authenticated api.Client for the logged in user with the specified ID.
// Unlike ClientWithPermissions, requests are made by a user rather than an API key.
func (w *webTestSuite) ClientAsUser(userID ulid.ULID, permissions []string) api.Client {
	claims := &auth.Claims{ClientID: "webTestSuite", Permissions: permissions}
	claims.SetSubjectID(auth.SubjectUser, userID)

	access, _, err := w.s.Issuer().CreateTokens(claims)
	w.Require().NoError(err, "could not create user access token")

	client, err := api.New(w.tsrv.URL, api.WithClient(w.tsrv.Client()), api.WithCreds(dirapi.Token(access)))
	w.Require().NoError(err, "could not create user api client")
	return client
}

// Returns a mock transaction with a single existing user with the specified role that
// can be retrieved, updated, and deleted.
func (w *webTestSuite) existingUserTx(userID ulid.ULID, role *models.Role) *mock.Tx {
	tx := w.mockTx()
	tx.OnRetrieveUser = func(emailOrUserID any) (*models.User, error) {
		if id, ok := emailOrUserID.(ulid.ULID); !ok || id != userID {
			return nil, dberr.ErrNotFound
		}

		user := &models.User{
			Model: models.Model{ID: userID, Created: time.Now().Add(-24 * time.Hour)},
			Name:  sql.NullString{String: "Jane Smith", Valid: true},
			Email: "jane.smith@example.com",
		}
		user.SetRole(role)
		return user, nil
	}
	tx.OnLookupRole = func(role string) (*models.Role, error) {
		return onLookupRole(context.Background(), role)
	}
	tx.OnUpdateUser = func(in *models.User, log *models.ComplianceAuditLog) error {
		return onUpdateUser(context.Background(), in, log)
	}
	tx.OnDeleteUser = func(id ulid.ULID, log *models.ComplianceAuditLog) error {
		if id != userID {
			return dberr.ErrNotFound
		}
		return nil
	}
	return tx
}

func (w *webTestSuite) TestUpdateUserAdminProtections() {
	require := w.Require()
	permissions := []string{"users:view", "users:manage"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	userID := ulid.MakeSecure()
	demote := &api.User{ID: userID, Name: "Jane Smith", Email: "jane.smith@example.com", Role: "compliance"}

	w.Run("SelfDemotion", func() {
		var updateCalled bool
		tx := w.existingUserTx(userID, adminRole)
		tx.OnUpdateUser = func(*models.User, *models.ComplianceAuditLog) error {
			updateCalled = true
			return nil
		}

		_, err := w.ClientAsUser(userID, permissions).UpdateUser(ctx, demote)
		require.Error(err, "expected an admin removing their own admin role to be rejected")
		require.Equal(http.StatusForbidden, api.ErrorStatus(err), "expected a 403 for self-demotion")
		require.ErrorContains(err, "you cannot remove your own admin role", "expected a self-demotion error message")
		require.False(updateCalled, "expected the user not to be updated on self-demotion")
		tx.AssertRollback(w.T())
	})

	w.Run("SelfUpdateAdmin", func() {
		tx := w.existingUserTx(userID, adminRole)

		in := &api.User{ID: userID, Name: "Jane Doe", Email: "jane.doe@example.com", Role: "admin"}
		out, err := w.ClientAsUser(userID, permissions).UpdateUser(ctx, in)
		require.NoError(err, "expected an admin to be able to update their own name and email")
		require.Equal("Admin", out.Role, "expected the admin role to be unchanged")
		tx.AssertCommit(w.T())
	})

	w.Run("DemoteOtherAdmin", func() {
		tx := w.existingUserTx(userID, adminRole)

		out, err := w.ClientAsUser(ulid.MakeSecure(), permissions).UpdateUser(ctx, demote)
		require.NoError(err, "expected an admin to be able to demote another admin")
		require.Equal("Compliance", out.Role, "expected the user to be demoted to compliance")
		tx.AssertCommit(w.T())
	})

	w.Run("APIKeyDemoteAdmin", func() {
		tx := w.existingUserTx(userID, adminRole)

		out, err := w.ClientWithPermissions(permissions).UpdateUser(ctx, demote)
		require.NoError(err, "expected an API key to be able to demote an admin")
		require.Equal("Compliance", out.Role, "expected the user to be demoted to compliance")
		tx.AssertCommit(w.T())
	})

	w.Run("LastAdmin", func() {
		tx := w.existingUserTx(userID, adminRole)
		tx.OnUpdateUser = func(*models.User, *models.ComplianceAuditLog) error {
			return dberr.ErrLastAdmin
		}

		_, err := w.ClientWithPermissions(permissions).UpdateUser(ctx, demote)
		require.Error(err, "expected demoting the last admin to be rejected")
		require.Equal(http.StatusConflict, api.ErrorStatus(err), "expected a 409 when demoting the last admin")
		require.ErrorContains(err, "cannot remove the last admin user", "expected a last admin error message")
		tx.AssertRollback(w.T())
	})
}

func (w *webTestSuite) TestDeleteUser() {
	require := w.Require()
	permissions := []string{"users:view", "users:manage"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	userID := ulid.MakeSecure()

	w.Run("Success", func() {
		tx := w.existingUserTx(userID, complianceRole)

		err := w.ClientWithPermissions(permissions).DeleteUser(ctx, userID)
		require.NoError(err, "expected the user to be deleted")
		tx.AssertCommit(w.T())
		w.store.AssertCalls(w.T(), "DeleteUser", 0)
	})

	w.Run("NotFound", func() {
		var deleteCalled bool
		tx := w.existingUserTx(userID, complianceRole)
		tx.OnDeleteUser = func(ulid.ULID, *models.ComplianceAuditLog) error {
			deleteCalled = true
			return nil
		}

		err := w.ClientWithPermissions(permissions).DeleteUser(ctx, ulid.MakeSecure())
		require.Error(err, "expected deleting a missing user to fail")
		require.Equal(http.StatusNotFound, api.ErrorStatus(err), "expected a 404 for a missing user")
		require.False(deleteCalled, "expected no delete for a missing user")
		tx.AssertRollback(w.T())
	})

	w.Run("SelfDeleteAdmin", func() {
		var deleteCalled bool
		tx := w.existingUserTx(userID, adminRole)
		tx.OnDeleteUser = func(ulid.ULID, *models.ComplianceAuditLog) error {
			deleteCalled = true
			return nil
		}

		err := w.ClientAsUser(userID, permissions).DeleteUser(ctx, userID)
		require.Error(err, "expected an admin deleting their own account to be rejected")
		require.Equal(http.StatusForbidden, api.ErrorStatus(err), "expected a 403 for an admin deleting their own account")
		require.ErrorContains(err, "you cannot delete your own admin account", "expected a self delete error message")
		require.False(deleteCalled, "expected the admin not to be deleted")
		tx.AssertRollback(w.T())
	})

	w.Run("DeleteOtherAdmin", func() {
		tx := w.existingUserTx(userID, adminRole)

		err := w.ClientAsUser(ulid.MakeSecure(), permissions).DeleteUser(ctx, userID)
		require.NoError(err, "expected an admin to be able to delete another admin")
		tx.AssertCommit(w.T())
	})

	w.Run("LastAdmin", func() {
		tx := w.existingUserTx(userID, adminRole)
		tx.OnDeleteUser = func(ulid.ULID, *models.ComplianceAuditLog) error {
			return dberr.ErrLastAdmin
		}

		err := w.ClientWithPermissions(permissions).DeleteUser(ctx, userID)
		require.Error(err, "expected deleting the last admin to be rejected")
		require.Equal(http.StatusConflict, api.ErrorStatus(err), "expected a 409 when deleting the last admin")
		require.ErrorContains(err, "cannot remove the last admin user", "expected a last admin error message")
		tx.AssertRollback(w.T())
	})
}

// Makes a raw request to the users API authenticated with an API key that has the
// specified permissions (or unauthenticated if permissions is nil). The body is sent
// as is so that malformed requests can be tested. If htmx is true, the request is
// made as an htmx request from the UI.
func (w *webTestSuite) doUsersRequest(method, path, body string, permissions []string, htmx bool) (rep *http.Response, out map[string]any) {
	require := w.Require()

	req, err := http.NewRequest(method, w.tsrv.URL+path, strings.NewReader(body))
	require.NoError(err, "could not create users request")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	if htmx {
		req.Header.Set("HX-Request", "true")
	}

	if permissions != nil {
		access, _, err := w.s.Issuer().CreateTokens(&auth.Claims{
			ClientID:         "webTestSuite",
			Permissions:      permissions,
			RegisteredClaims: jwt.RegisteredClaims{Subject: "k" + ulid.MakeSecure().String()},
		})
		require.NoError(err, "could not create access token")
		req.Header.Set("Authorization", "Bearer "+access)
	}

	rep, err = w.tsrv.Client().Do(req)
	require.NoError(err, "could not execute users request")
	defer rep.Body.Close()

	// NOTE: the body is decoded regardless of the Content-Type because c.BindJSON sets
	// a text/plain content type on parse errors before the handler writes JSON.
	data, err := io.ReadAll(rep.Body)
	require.NoError(err, "could not read users reply")

	out = make(map[string]any)
	if len(data) > 0 {
		require.NoError(json.Unmarshal(data, &out), "could not decode users reply")
	}
	return rep, out
}

func (w *webTestSuite) TestUserRequestValidation() {
	require := w.Require()
	manage := []string{"users:view", "users:manage"}
	userID := ulid.MakeSecure()
	userPath := "/v1/users/" + userID.String()

	// Returns a valid user request body with the specified fields replaced.
	body := func(fields map[string]any) string {
		in := map[string]any{"id": userID.String(), "name": "Jane Doe", "email": "jane@example.com", "role": "compliance"}
		for key, val := range fields {
			if val == nil {
				delete(in, key)
			} else {
				in[key] = val
			}
		}

		data, err := json.Marshal(in)
		require.NoError(err, "could not marshal request body")
		return string(data)
	}

	testCases := []struct {
		name   string
		method string
		path   string
		body   string
		status int
		err    string
	}{
		// Update user
		{"UpdateInvalidULID", http.MethodPut, "/v1/users/notanid", body(nil), http.StatusNotFound, "user not found"},
		{"UpdateMalformedJSON", http.MethodPut, userPath, `{"name": `, http.StatusBadRequest, "could not parse user data"},
		{"UpdateMissingID", http.MethodPut, userPath, body(map[string]any{"id": nil}), http.StatusBadRequest, "id required for this resource"},
		{"UpdateIDMismatch", http.MethodPut, userPath, body(map[string]any{"id": ulid.MakeSecure().String()}), http.StatusBadRequest, "resource id does not match target"},
		{"UpdateMissingEmail", http.MethodPut, userPath, body(map[string]any{"email": nil}), http.StatusUnprocessableEntity, "missing email: this field is required"},
		{"UpdateInvalidEmail", http.MethodPut, userPath, body(map[string]any{"email": "jane"}), http.StatusUnprocessableEntity, "invalid field email: must be a valid email address"},
		{"UpdateDisplayNameEmail", http.MethodPut, userPath, body(map[string]any{"email": "Jane <jane@example.com>"}), http.StatusUnprocessableEntity, "invalid field email: must be a valid email address"},
		{"UpdateMissingRole", http.MethodPut, userPath, body(map[string]any{"role": nil}), http.StatusUnprocessableEntity, "missing role: this field is required"},
		{"UpdateReadOnlyPassword", http.MethodPut, userPath, body(map[string]any{"password": "Supersecret1!"}), http.StatusUnprocessableEntity, "read-only field password: this field cannot be written by the user"},
		{"UpdateReadOnlyLastLogin", http.MethodPut, userPath, body(map[string]any{"last_login": time.Now().Format(time.RFC3339)}), http.StatusUnprocessableEntity, "read-only field last_login: this field cannot be written by the user"},

		// Create user
		{"CreateMalformedJSON", http.MethodPost, "/v1/users", `{"name": `, http.StatusBadRequest, ""},
		{"CreateInvalidEmail", http.MethodPost, "/v1/users", body(map[string]any{"id": nil, "email": "jane@"}), http.StatusUnprocessableEntity, "invalid field email: must be a valid email address"},
		{"CreateMissingRole", http.MethodPost, "/v1/users", body(map[string]any{"id": nil, "role": nil}), http.StatusUnprocessableEntity, "missing role: this field is required"},
		{"CreateUnknownRole", http.MethodPost, "/v1/users", body(map[string]any{"id": nil, "role": "superuser"}), http.StatusBadRequest, "unknown role"},

		// Delete user
		{"DeleteInvalidULID", http.MethodDelete, "/v1/users/notanid", "", http.StatusNotFound, "user not found"},
	}

	for _, tc := range testCases {
		w.Run(tc.name, func() {
			w.store.OnLookupRole = onLookupRole

			rep, out := w.doUsersRequest(tc.method, tc.path, tc.body, manage, false)
			require.Equal(tc.status, rep.StatusCode, "unexpected status code for %s", tc.name)
			if tc.err != "" {
				require.Contains(out["error"], tc.err, "unexpected error message for %s", tc.name)
			}

			// Invalid requests must be rejected before any database transaction is started.
			w.store.AssertCalls(w.T(), "Begin", 0)
			w.store.AssertCalls(w.T(), "CreateUser", 0)
		})
	}
}

func (w *webTestSuite) TestUserRequestPermissions() {
	require := w.Require()
	userID := ulid.MakeSecure()
	userPath := "/v1/users/" + userID.String()
	updateBody := `{"id": "` + userID.String() + `", "name": "Jane Doe", "email": "jane@example.com", "role": "compliance"}`
	createBody := `{"name": "Jane Doe", "email": "jane@example.com", "role": "compliance"}`

	testCases := []struct {
		name        string
		method      string
		path        string
		body        string
		permissions []string
		status      int
	}{
		{"CreateUnauthenticated", http.MethodPost, "/v1/users", createBody, nil, http.StatusUnauthorized},
		{"CreateViewOnly", http.MethodPost, "/v1/users", createBody, []string{"users:view"}, http.StatusForbidden},
		{"UpdateUnauthenticated", http.MethodPut, userPath, updateBody, nil, http.StatusUnauthorized},
		{"UpdateViewOnly", http.MethodPut, userPath, updateBody, []string{"users:view"}, http.StatusForbidden},
		{"UpdateOtherPermissions", http.MethodPut, userPath, updateBody, []string{"counterparties:manage", "accounts:manage"}, http.StatusForbidden},
		{"DeleteUnauthenticated", http.MethodDelete, userPath, "", nil, http.StatusUnauthorized},
		{"DeleteViewOnly", http.MethodDelete, userPath, "", []string{"users:view"}, http.StatusForbidden},
	}

	for _, tc := range testCases {
		w.Run(tc.name, func() {
			rep, _ := w.doUsersRequest(tc.method, tc.path, tc.body, tc.permissions, false)
			require.Equal(tc.status, rep.StatusCode, "unexpected status code for %s", tc.name)

			// Unauthorized requests must never reach the database.
			w.store.AssertCalls(w.T(), "Begin", 0)
			w.store.AssertCalls(w.T(), "CreateUser", 0)
		})
	}
}

// The test server has the UI disabled so htmx requests are rejected with a 503; this
// test calls the handler directly with an htmx request instead.
func (w *webTestSuite) TestUpdateUserHTMX() {
	require := w.Require()
	userID := ulid.MakeSecure()
	tx := w.existingUserTx(userID, complianceRole)

	body := `{"id": "` + userID.String() + `", "name": "Jane Doe", "email": "Jane.Doe@Example.com", "role": "observer"}`

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/v1/users/"+userID.String(), strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("HX-Request", "true")
	c.Params = gin.Params{{Key: "id", Value: userID.String()}}

	w.s.UpdateUser(c)
	c.Writer.WriteHeaderNow()

	rep := rec.Result()
	require.Equal(http.StatusNoContent, rep.StatusCode, "expected no content for a successful htmx update")
	require.Equal("users-updated", rep.Header.Get("HX-Trigger"), "expected the users list to be refreshed after an htmx update")
	tx.AssertCommit(w.T())
}
