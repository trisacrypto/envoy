package web

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"go.rtnl.ai/ulid"

	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"github.com/trisacrypto/envoy/pkg/web/api/v1"
	"github.com/trisacrypto/envoy/pkg/web/auth/passwords"
	"github.com/trisacrypto/envoy/pkg/web/htmx"
	"github.com/trisacrypto/envoy/pkg/web/scene"
)

func (s *Server) ListUsers(c *gin.Context) {
	var (
		err  error
		in   *api.UserListQuery
		page *models.UserPage
		out  *api.UserList
	)

	// Parse the URL parameters from the input request
	in = &api.UserListQuery{}
	if err = c.BindQuery(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse page query request"))
		return
	}

	if err = in.Validate(); err != nil {
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// TODO: implement better pagination mechanism (with pagination tokens)

	// Fetch the list of users from the database
	if page, err = s.store.ListUsers(c.Request.Context(), in.Query()); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process user list request"))
		return
	}

	// Convert the users page into a users list object
	if out, err = api.NewUserList(page); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process user list request"))
		return
	}

	// Content negotiation
	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "partials/users/list.html",
		HTMLData: scene.New(c).WithAPIData(out),
	})
}

func (s *Server) CreateUser(c *gin.Context) {
	var (
		err      error
		in       *api.User
		user     *models.User
		role     *models.Role
		password string
		out      *api.User
	)

	// Parse the model from the POST request
	in = &api.User{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse user data"))
		return
	}

	if !in.ID.IsZero() {
		c.JSON(http.StatusBadRequest, api.Error("cannot specify an id when creating a user"))
		return
	}

	if err = in.Validate(); err != nil {
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// Validate the role in the database
	if role, err = s.store.LookupRole(c.Request.Context(), in.Role); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusBadRequest, api.Error(api.ValidationError(nil, api.IncorrectField("role", "unknown role - specify one of admin, compliance, or observer"))))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process create user request"))
		return
	}

	// Convert the API serializer into a database model
	if user, err = in.Model(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Set the role on the user
	user.SetRole(role)

	// Create a password for the user -- the user cannot specify one themselves, but
	// the password will be returned to the user after the API call.
	password = passwords.AlphaNumeric(12)
	if user.Password, err = passwords.CreateDerivedKey(password); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not complete create user request"))
		return
	}

	// Create the model in the database (which will update the pointer)
	if err = s.store.CreateUser(c.Request.Context(), user, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.CreateUser()"},
	}); err != nil {
		// NOTE: the role was validated above and the password is randomly generated, so
		// the only constraint violation expected here is a duplicate email address.
		if errors.Is(err, dberr.ErrAlreadyExists) {
			c.JSON(http.StatusConflict, api.Error(ErrUserEmailExists))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// Convert the model back to an API response
	if out, err = api.NewUser(user); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process create user request"))
		return
	}

	// Ensure the created password is returned back to the user
	out.Password = password

	// Add HTMX Trigger to reload the API Key List
	c.Header(htmx.HXTriggerAfterSwap, htmx.UsersUpdated)

	c.Negotiate(http.StatusCreated, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		JSONData: out,
		HTMLData: scene.New(c).WithAPIData(out),
		HTMLName: "partials/users/created.html",
	})
}

func (s *Server) UserDetail(c *gin.Context) {
	var (
		err    error
		userID ulid.ULID
		query  *api.UserQuery
		user   *models.User
		out    *api.User
	)

	// Parse the userID from the URL
	if userID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("user not found"))
		return
	}

	// Parse the user query
	query = &api.UserQuery{}
	if err = c.BindQuery(query); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse user query in request"))
		return
	}

	// Fetch the model from the database
	if user, err = s.store.RetrieveUser(c.Request.Context(), userID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("user not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("unable to fetch specified user"))
		return
	}

	if out, err = api.NewUser(user); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("unable to fetch specified user"))
		return
	}

	// Determine the HTML template to render based on the query
	// NOTE: if no query is provided, the UserQuery defaults to 'user'
	var template string
	switch query.Detail {
	case api.DetailUser:
		template = "partials/users/detail.html"
	case api.DetailPassword:
		template = "partials/users/password.html"
	default:
		c.Error(fmt.Errorf("unhandled detail query '%q'", query.Detail))
		template = "partials/users/detail.html"
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLData: scene.New(c).WithAPIData(out),
		HTMLName: template,
	})
}

func (s *Server) UpdateUser(c *gin.Context) {
	var (
		err    error
		userID ulid.ULID
		user   *models.User
		role   *models.Role
		in     *api.User
		out    *api.User
	)

	// Parse the userID from the URL
	if userID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("user not found"))
		return
	}

	// Parse the user data for the update request
	in = &api.User{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse user data"))
		return
	}

	// Sanity check
	if err = CheckIDMatch(in.ID, userID); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Validation
	if err = in.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// Retrieve, validate, and update the user in a single transaction so that the
	// update is applied to the current state of the user in the database.
	var tx txn.Txn
	if tx, err = s.store.Begin(c.Request.Context(), nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process update user request"))
		return
	}
	defer tx.Rollback()

	// Fetch the existing user so that fields not managed by this endpoint (e.g. the
	// created and last login timestamps) are preserved and returned in the response.
	if user, err = tx.RetrieveUser(userID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("user not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process update user request"))
		return
	}

	// Validate the role in the database
	if role, err = tx.LookupRole(in.Role); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusBadRequest, api.Error(api.ValidationError(nil, api.IncorrectField("role", "unknown role - specify one of admin, compliance, or observer"))))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process update user request"))
		return
	}

	// Admins cannot remove their own admin role.
	if user.IsAdmin() && !role.IsAdmin() && s.isRequester(c, userID) {
		c.JSON(http.StatusForbidden, api.Error(ErrSelfDemotion))
		return
	}

	// Only the name, email address, and role can be updated by this endpoint.
	user.Name = sql.NullString{String: in.Name, Valid: in.Name != ""}
	user.Email = api.NormalizeEmail(in.Email)
	user.SetRole(role)

	if err = tx.UpdateUser(user, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.UpdateUser()"},
	}); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("user not found"))
			return
		}

		// NOTE: the role was validated above and the password is not updated, so the
		// only constraint violation expected here is a duplicate email address.
		if errors.Is(err, dberr.ErrAlreadyExists) {
			c.JSON(http.StatusConflict, api.Error(ErrUserEmailExists))
			return
		}

		if errors.Is(err, dberr.ErrLastAdmin) {
			c.JSON(http.StatusConflict, api.Error(ErrLastAdmin))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if err = tx.Commit(); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process update user request"))
		return
	}

	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.UsersUpdated)
		return
	}

	// Convert model back to an API response
	if out, err = api.NewUser(user); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLData: scene.New(c).WithAPIData(out),
		HTMLName: "user_update.html",
	})
}

func (s *Server) DeleteUser(c *gin.Context) {
	var (
		err    error
		userID ulid.ULID
		user   *models.User
		tx     txn.Txn
	)

	// Parse the userID from the URL
	if userID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("user not found"))
		return
	}

	// Retrieve and delete the user in a single transaction.
	if tx, err = s.store.Begin(c.Request.Context(), nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process delete user request"))
		return
	}
	defer tx.Rollback()

	if user, err = tx.RetrieveUser(userID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("user not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process delete user request"))
		return
	}

	// Admins cannot delete their own account.
	if user.IsAdmin() && s.isRequester(c, userID) {
		c.JSON(http.StatusForbidden, api.Error(ErrSelfDelete))
		return
	}

	// Delete the user from the database
	// TODO: for audit purposes we may simply want to move the user to a revoked table.
	if err = tx.DeleteUser(userID, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.DeleteUser()"},
	}); err != nil {
		switch {
		case errors.Is(err, dberr.ErrNotFound):
			c.JSON(http.StatusNotFound, api.Error("user not found"))
		case errors.Is(err, dberr.ErrLastAdmin):
			c.JSON(http.StatusConflict, api.Error(ErrLastAdmin))
		default:
			c.Error(err)
			c.JSON(http.StatusInternalServerError, api.Error("could not process delete user request"))
		}
		return
	}

	if err = tx.Commit(); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process delete user request"))
		return
	}

	switch c.NegotiateFormat(binding.MIMEJSON, binding.MIMEHTML) {
	case binding.MIMEJSON:
		c.JSON(http.StatusOK, api.Reply{Success: true})
	case binding.MIMEHTML:
		htmx.Trigger(c, htmx.UsersUpdated)
	}
}

func (s *Server) ChangeUserPassword(c *gin.Context) {
	var (
		err        error
		userID     ulid.ULID
		in         *api.UserPassword
		derivedKey string
	)

	// Parse the userID from the URL
	if userID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("user not found"))
		return
	}

	// Parse the user data for the update request
	in = &api.UserPassword{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse password change request"))
		return
	}

	// Validation
	if err = in.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// Create derived key from requested password reset
	if derivedKey, err = passwords.CreateDerivedKey(in.Password); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not complete change user password request"))
		return
	}

	// Set the password for the specified user
	if err = s.store.SetUserPassword(c.Request.Context(), userID, derivedKey); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("user not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not complete change user password request"))
		return
	}

	// TODO: email the user the password if requested

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		HTMLData: scene.Scene{"UserID": userID},
		JSONData: api.Reply{Success: true},
		HTMLName: "user_password_changed.html",
	})
}
