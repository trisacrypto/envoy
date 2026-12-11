package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/gin-gonic/gin"

	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	api "github.com/trisacrypto/envoy/pkg/web/api/v1"
	"github.com/trisacrypto/envoy/pkg/web/auth"
	"go.rtnl.ai/ulid"
)

// The profile endpoints are UI-only: JSON API requests receive a 406 and the test
// server has the UI disabled. These tests therefore call the handler directly with a
// test context containing the logged in user's claims and an htmx request.
func (w *webTestSuite) doProfileRequest(userID ulid.ULID, method string, in any) (rep *http.Response, out *api.Reply) {
	require := w.Require()

	claims := &auth.Claims{ClientID: "webTestSuite"}
	claims.SetSubjectID(auth.SubjectUser, userID)

	body, err := json.Marshal(in)
	require.NoError(err, "could not marshal profile request body")

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, "/v1/profile", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("HX-Request", "true")
	c.Set(auth.ContextUserClaims, claims)

	switch method {
	case http.MethodPut:
		w.s.UpdateProfile(c)
	default:
		require.FailNow("unhandled profile request method", "method %s", method)
	}

	rep = rec.Result()
	out = &api.Reply{}
	if strings.HasPrefix(rep.Header.Get("Content-Type"), "application/json") {
		require.NoError(json.NewDecoder(rep.Body).Decode(out), "could not decode profile reply")
	}
	return rep, out
}

func (w *webTestSuite) TestUpdateProfile() {
	require := w.Require()
	userID := ulid.MakeSecure()

	onRetrieveUser := func(ctx context.Context, emailOrUserID any) (*models.User, error) {
		return &models.User{Model: models.Model{ID: userID}, Email: "jane@example.com"}, nil
	}

	w.Run("DuplicateEmail", func() {
		var updatedEmail string
		w.store.OnRetrieveUser = onRetrieveUser
		w.store.OnUpdateUser = func(ctx context.Context, in *models.User, log *models.ComplianceAuditLog) error {
			updatedEmail = in.Email
			return onUpdateUser(ctx, in, log)
		}

		rep, out := w.doProfileRequest(userID, http.MethodPut, &api.User{Name: "Jane Doe", Email: " Existing@Example.com ", Role: "observer"})
		require.Equal(http.StatusConflict, rep.StatusCode, "expected a 409 conflict for a duplicate email")
		require.Equal("a user with this email address already exists", out.Error, "expected a duplicate email error message")
		require.Equal(existingUserEmail, updatedEmail, "expected the email to be normalized before updating the store")
	})

	w.Run("NotFound", func() {
		w.store.OnRetrieveUser = onRetrieveUser
		w.store.OnUpdateUser = func(context.Context, *models.User, *models.ComplianceAuditLog) error {
			return dberr.ErrNotFound
		}

		rep, out := w.doProfileRequest(userID, http.MethodPut, &api.User{Name: "Jane Doe", Email: "jane@example.com", Role: "observer"})
		require.Equal(http.StatusNotFound, rep.StatusCode, "expected a 404 when the profile is deleted before update")
		require.Equal("profile not found", out.Error, "expected a profile not found error message")
	})
}
