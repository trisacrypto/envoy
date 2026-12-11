package web_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	api "github.com/trisacrypto/envoy/pkg/web/api/v1"
	"github.com/trisacrypto/envoy/pkg/web/auth"
	"go.rtnl.ai/ulid"
)

// Returns claims for a logged in user with the specified ID.
func userClaims(userID ulid.ULID) *auth.Claims {
	claims := &auth.Claims{ClientID: "webTestSuite"}
	claims.SetSubjectID(auth.SubjectUser, userID)
	return claims
}

// The profile endpoints are UI-only: JSON API requests receive a 406 and the test
// server has the UI disabled. These tests therefore call the handler directly with a
// test context containing the claims and an htmx request. The Accept header requests
// JSON so that the response can be inspected without rendering the HTML templates.
func (w *webTestSuite) doProfileRequest(claims *auth.Claims, method string, in any) (rep *http.Response, out map[string]any) {
	require := w.Require()

	body, err := json.Marshal(in)
	require.NoError(err, "could not marshal profile request body")

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, "/v1/profile", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Accept", "application/json")
	c.Request.Header.Set("HX-Request", "true")
	c.Set(auth.ContextUserClaims, claims)

	switch method {
	case http.MethodPut:
		w.s.UpdateProfile(c)
	case http.MethodDelete:
		w.s.DeleteProfile(c)
	default:
		require.FailNow("unhandled profile request method", "method %s", method)
	}

	// The gin engine normally writes the header after the handler returns (e.g. for
	// responses with no body); do that here since the handler is called directly.
	c.Writer.WriteHeaderNow()

	rep = rec.Result()
	out = make(map[string]any)
	if strings.HasPrefix(rep.Header.Get("Content-Type"), "application/json") {
		require.NoError(json.NewDecoder(rep.Body).Decode(&out), "could not decode profile reply")
	}
	return rep, out
}

func (w *webTestSuite) TestUpdateProfile() {
	require := w.Require()
	ctx := context.Background()

	// The logged in user whose profile is being updated by the tests.
	userID := ulid.MakeSecure()
	created := time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC)
	lastLogin := time.Date(2026, 11, 30, 9, 30, 0, 0, time.UTC)

	// Returns a mock transaction where the logged in user can be retrieved and updated.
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

		// The role in the request must be ignored: users cannot change their own role.
		rep, out := w.doProfileRequest(userClaims(userID), http.MethodPut, &api.User{Name: "Jane Doe", Email: " Jane.Doe@Example.com ", Role: "admin"})
		require.Equal(http.StatusOK, rep.StatusCode, "expected the profile to be updated")
		require.Equal("Jane Doe", out["name"], "expected the profile name to be changed")
		require.Equal("jane.doe@example.com", out["email"], "expected the profile email to be normalized")
		require.Equal("Compliance", out["role"], "expected the user's role not to be changed by a profile update")
		require.Equal(created.Format(time.RFC3339), out["created"], "expected the created timestamp to be preserved")

		require.NotNil(updated, "expected the transaction to be called to update the user")
		require.Equal(int64(2), updated.RoleID, "expected the existing role ID to be passed to the store")
		require.Equal("$argon2id$derived-key", updated.Password, "expected the existing password to be preserved on the model")
		tx.AssertCommit(w.T())
		w.store.AssertCalls(w.T(), "UpdateUser", 0)
	})

	w.Run("DuplicateEmail", func() {
		tx := setupTx()

		rep, out := w.doProfileRequest(userClaims(userID), http.MethodPut, &api.User{Name: "Jane Doe", Email: " Existing@Example.com ", Role: "compliance"})
		require.Equal(http.StatusConflict, rep.StatusCode, "expected a 409 conflict for a duplicate email")
		require.Equal("a user with this email address already exists", out["error"], "expected a duplicate email error message")
		tx.AssertRollback(w.T())
	})

	w.Run("NotFound", func() {
		var updateCalled bool
		tx := setupTx()
		tx.OnUpdateUser = func(*models.User, *models.ComplianceAuditLog) error {
			updateCalled = true
			return nil
		}

		rep, out := w.doProfileRequest(userClaims(ulid.MakeSecure()), http.MethodPut, &api.User{Name: "Jane Doe", Email: "jane@example.com", Role: "compliance"})
		require.Equal(http.StatusNotFound, rep.StatusCode, "expected a 404 when the logged in user does not exist")
		require.Equal("profile not found", out["error"], "expected a profile not found error message")
		require.False(updateCalled, "expected the user not to be updated if it does not exist")
		tx.AssertRollback(w.T())
	})

	w.Run("DeletedBeforeUpdate", func() {
		tx := setupTx()
		tx.OnUpdateUser = func(*models.User, *models.ComplianceAuditLog) error {
			return dberr.ErrNotFound
		}

		rep, out := w.doProfileRequest(userClaims(userID), http.MethodPut, &api.User{Name: "Jane Doe", Email: "jane@example.com", Role: "compliance"})
		require.Equal(http.StatusNotFound, rep.StatusCode, "expected a 404 when the profile is deleted before update")
		require.Equal("profile not found", out["error"], "expected a profile not found error message")
		tx.AssertRollback(w.T())
	})

	w.Run("APIKeySubject", func() {
		claims := &auth.Claims{ClientID: "webTestSuite"}
		claims.SetSubjectID(auth.SubjectAPIKey, ulid.MakeSecure())

		rep, out := w.doProfileRequest(claims, http.MethodPut, &api.User{Name: "Jane Doe", Email: "jane@example.com", Role: "compliance"})
		require.Equal(http.StatusNotFound, rep.StatusCode, "expected a 404 since API keys do not have a profile")
		require.Equal("profile not found", out["error"], "expected a profile not found error message")
		w.store.AssertCalls(w.T(), "Begin", 0)
	})

	w.Run("CommitFailed", func() {
		tx := setupTx()
		tx.OnCommit = func() error {
			return sql.ErrConnDone
		}

		rep, _ := w.doProfileRequest(userClaims(userID), http.MethodPut, &api.User{Name: "Jane Doe", Email: "jane@example.com", Role: "compliance"})
		require.Equal(http.StatusInternalServerError, rep.StatusCode, "expected a 500 if the transaction cannot be committed")
	})
}

func (w *webTestSuite) TestDeleteProfile() {
	require := w.Require()
	userID := ulid.MakeSecure()

	w.Run("Success", func() {
		tx := w.existingUserTx(userID, complianceRole)

		rep, _ := w.doProfileRequest(userClaims(userID), http.MethodDelete, nil)
		require.Equal(http.StatusNoContent, rep.StatusCode, "expected the profile to be deleted")
		require.Equal("/login", rep.Header.Get("HX-Redirect"), "expected the user to be redirected to the login page")
		tx.AssertCommit(w.T())
		w.store.AssertCalls(w.T(), "DeleteUser", 0)
	})

	w.Run("AdminSelfDelete", func() {
		var deleteCalled bool
		tx := w.existingUserTx(userID, adminRole)
		tx.OnDeleteUser = func(ulid.ULID, *models.ComplianceAuditLog) error {
			deleteCalled = true
			return nil
		}

		rep, out := w.doProfileRequest(userClaims(userID), http.MethodDelete, nil)
		require.Equal(http.StatusForbidden, rep.StatusCode, "expected a 403 for an admin deleting their own account")
		require.Equal("you cannot delete your own admin account", out["error"], "expected a self delete error message")
		require.False(deleteCalled, "expected the admin not to be deleted")
		tx.AssertRollback(w.T())
	})

	w.Run("NotFound", func() {
		tx := w.existingUserTx(userID, complianceRole)

		rep, out := w.doProfileRequest(userClaims(ulid.MakeSecure()), http.MethodDelete, nil)
		require.Equal(http.StatusNotFound, rep.StatusCode, "expected a 404 when the logged in user does not exist")
		require.Equal("profile not found", out["error"], "expected a profile not found error message")
		tx.AssertRollback(w.T())
	})

	w.Run("CommitFailed", func() {
		tx := w.existingUserTx(userID, complianceRole)
		tx.OnCommit = func() error {
			return sql.ErrConnDone
		}

		rep, _ := w.doProfileRequest(userClaims(userID), http.MethodDelete, nil)
		require.Equal(http.StatusInternalServerError, rep.StatusCode, "expected a 500 if the transaction cannot be committed")
	})
}

func (w *webTestSuite) TestUpdateProfileValidation() {
	require := w.Require()
	userID := ulid.MakeSecure()

	w.Run("APIRequest", func() {
		// Profile endpoints are UI-only so JSON API requests are not acceptable.
		body, err := json.Marshal(&api.User{Name: "Jane Doe", Email: "jane@example.com"})
		require.NoError(err, "could not marshal profile request body")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/v1/profile", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Accept", "application/json")
		c.Set(auth.ContextUserClaims, userClaims(userID))

		w.s.UpdateProfile(c)
		require.Equal(http.StatusNotAcceptable, rec.Code, "expected a 406 for a JSON API request")
		w.store.AssertCalls(w.T(), "Begin", 0)
	})

	testCases := []struct {
		name string
		in   *api.User
		err  string
	}{
		{"MissingEmail", &api.User{Name: "Jane Doe", Role: "compliance"}, "missing email: this field is required"},
		{"InvalidEmail", &api.User{Name: "Jane Doe", Email: "jane@", Role: "compliance"}, "invalid field email: must be a valid email address"},
		{"ReadOnlyPassword", &api.User{Name: "Jane Doe", Email: "jane@example.com", Password: "Supersecret1!", Role: "compliance"}, "read-only field password: this field cannot be written by the user"},
	}

	for _, tc := range testCases {
		w.Run(tc.name, func() {
			rep, out := w.doProfileRequest(userClaims(userID), http.MethodPut, tc.in)
			require.Equal(http.StatusUnprocessableEntity, rep.StatusCode, "expected a 422 for %s", tc.name)
			require.Contains(out["error"], tc.err, "unexpected error message for %s", tc.name)
			w.store.AssertCalls(w.T(), "Begin", 0)
		})
	}
}
