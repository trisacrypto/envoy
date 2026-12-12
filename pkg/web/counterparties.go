package web

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/skip2/go-qrcode"
	"github.com/trisacrypto/envoy/pkg/enum"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"github.com/trisacrypto/envoy/pkg/web/api/v1"
	"github.com/trisacrypto/envoy/pkg/web/htmx"
	"github.com/trisacrypto/envoy/pkg/web/scene"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"go.rtnl.ai/ulid"
)

const defaultSearchLimit = 10

func (s *Server) SearchCounterparties(c *gin.Context) {
	var (
		err  error
		in   *api.SearchQuery
		page *models.CounterpartyPage
		out  *api.CounterpartyList
	)

	// Parse the URL parameters from the input request
	in = &api.SearchQuery{}
	if err = c.BindQuery(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse counterparties search request"))
		return
	}

	if err = in.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Set the default value on the limit
	if in.Limit == 0 {
		in.Limit = defaultSearchLimit
	}

	if page, err = s.store.SearchCounterparties(c.Request.Context(), in.Model()); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process counterparty list request"))
		return
	}

	// Convert the counterparties page into an api response
	if out, err = api.NewCounterpartyList(page); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process counterparty list request"))
		return
	}

	c.JSON(http.StatusOK, out)
}

func (s *Server) ListCounterparties(c *gin.Context) {
	page, status, err := s.loadCounterpartyList(c, false)
	if err != nil {
		if status == http.StatusInternalServerError {
			c.Error(err)
			c.JSON(status, api.Error("could not process counterparty list request"))
		} else {
			c.JSON(status, api.Error(err))
		}
		return
	}

	// Convert the counterparties page into an api response
	out, err := api.NewCounterpartyList(page)
	if err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process counterparty list request"))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "partials/counterparties/list.html",
		HTMLData: scene.New(c).WithAPIData(out),
	})
}

func (s *Server) ListCounterpartyOptions(c *gin.Context) {
	page, status, err := s.loadCounterpartyList(c, true)
	if err != nil && status != http.StatusInternalServerError {
		c.JSON(status, api.Error(err))
		return
	}

	ctx := scene.New(c)
	if err != nil {
		c.Error(err)
		ctx["Unavailable"] = true
	} else {
		ctx["Counterparties"] = page.Counterparties
	}

	c.HTML(http.StatusOK, "partials/counterparties/options.html", ctx)
}

func (s *Server) loadCounterpartyList(c *gin.Context, requireProtocol bool) (*models.CounterpartyPage, int, error) {
	in := &api.CounterpartyQuery{}
	if err := c.ShouldBindQuery(in); err != nil {
		c.Error(err)
		return nil, http.StatusBadRequest, errors.New("could not parse page query request")
	}
	if err := in.Validate(); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if requireProtocol && in.Protocol == "" {
		return nil, http.StatusBadRequest, api.MissingField("protocol")
	}

	// TODO: implement better pagination mechanism (with pagination tokens)
	page, err := s.store.ListCounterparties(c.Request.Context(), in.Query())
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	return page, http.StatusOK, nil
}

func (s *Server) CreateCounterparty(c *gin.Context) {
	var (
		err          error
		in           *api.Counterparty
		query        *api.EncodingQuery
		counterparty *models.Counterparty
		out          *api.Counterparty
	)

	// Parse the model from the POST reqeust
	in = &api.Counterparty{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse counterparty data"))
		return
	}

	query = &api.EncodingQuery{}
	if err = c.BindQuery(query); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse encoding query"))
		return
	}

	if err = query.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	in.SetEncoding(query)
	if err = in.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// Validate the counterparty input
	if !in.ID.IsZero() {
		c.JSON(http.StatusBadRequest, api.Error("cannot specify an id when creating a counterparty"))
		return
	}

	// Covert the API serializer into a database model
	if counterparty, err = in.Model(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// The source of the counterparty created by the API is user entry
	counterparty.Source = enum.SourceUserEntry

	// Ensure the website has a protocol (only return if a valid string is unparseable)
	if counterparty.Website.String, err = counterparty.NormalizedWebsite(); err != nil {
		if !errors.Is(err, dberr.ErrNullString) {
			c.Error(err)
			c.JSON(http.StatusBadRequest, api.Error("invalid website url"))
			return
		}
	}

	// Create the model in the database (which will update the pointer)
	if err = s.store.CreateCounterparty(c.Request.Context(), counterparty, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.CreateCounterparty()"},
	}); err != nil {
		c.Error(err)
		if errors.Is(err, dberr.ErrAlreadyExists) {
			c.JSON(http.StatusConflict, api.Error(fmt.Errorf("counterparty already exists: %s", counterparty.CommonName)))
			return
		}

		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.CounterpartyCreated)
		return
	}

	// Convert the model back to an API response
	if out, err = api.NewCounterparty(counterparty, query); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.JSON(http.StatusCreated, out)
}

func (s *Server) CounterpartyDetail(c *gin.Context) {
	var (
		err          error
		query        *api.EncodingQuery
		counterparty *models.Counterparty
		out          *api.Counterparty
	)

	// Parse the query parameters from the input request.
	query = &api.EncodingQuery{}
	if err = c.BindQuery(query); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse encoding query"))
		return
	}

	if err = query.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Fetch the model from the database
	if counterparty, err = s.RetrieveCounterparty(c); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// Convert the model into an API response
	if out, err = api.NewCounterparty(counterparty, query); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.JSON(http.StatusOK, out)
}

// Helper function to retrieve a counterparty detail for the counterparties UI pages and the API.
func (s *Server) RetrieveCounterparty(c *gin.Context) (*models.Counterparty, error) {
	var (
		err            error
		counterpartyID ulid.ULID
		counterparty   *models.Counterparty
	)

	// Parse the counterpartyID passed in from the URL.
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		return nil, ErrNotFound
	}

	// Fetch the model from the database.
	if counterparty, err = s.store.RetrieveCounterparty(c.Request.Context(), counterpartyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			return nil, ErrNotFound
		}

		return nil, err
	}

	return counterparty, nil
}

func (s *Server) UpdateCounterpartyPreview(c *gin.Context) {
	var (
		err            error
		counterpartyID ulid.ULID
		query          *api.EncodingQuery
		counterparty   *models.Counterparty
		out            *api.Counterparty
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	query = &api.EncodingQuery{}
	if err = c.BindQuery(query); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse encoding query"))
		return
	}

	if err = query.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Fetch the model from the database
	if counterparty, err = s.store.RetrieveCounterparty(c.Request.Context(), counterpartyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if out, err = api.NewCounterparty(counterparty, query); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "counterparty_preview.html",
	})
}

func (s *Server) UpdateCounterparty(c *gin.Context) {
	var (
		err            error
		counterpartyID ulid.ULID
		original       *models.Counterparty
		counterparty   *models.Counterparty
		query          *api.EncodingQuery
		in             *api.Counterparty
		out            *api.Counterparty
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Parse the counterparty data to PUT to the endpoint
	in = &api.Counterparty{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse counterparty data"))
		return
	}

	query = &api.EncodingQuery{}
	if err = c.BindQuery(query); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse encoding query"))
		return
	}

	if err = query.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Sanity check
	if err = CheckIDMatch(in.ID, counterpartyID); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Ensure that only user sourced entries can be edited.
	if ok, _ := enum.CheckSource(in.Source, enum.SourceUnknown, enum.SourceUserEntry); !ok {
		c.JSON(http.StatusConflict, api.Error("only user entered records can be updated"))
		return
	}

	in.SetEncoding(query)
	if err = in.Validate(); err != nil {
		c.Error(err)
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	if counterparty, err = in.Model(); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Ensure the user is not trying to overwrite an entity created by another source
	if original, err = s.store.RetrieveCounterparty(c.Request.Context(), counterpartyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if original.Source != enum.SourceUserEntry {
		c.JSON(http.StatusConflict, api.Error("only user created records can be edited"))
		return
	}

	// Ensure that the source is always set to the original source for API updates
	// (e.g. overwrite source unknown)
	counterparty.Source = original.Source
	counterparty.DirectoryID = original.DirectoryID
	counterparty.RegisteredDirectory = original.RegisteredDirectory

	// Ensure the website has a protocol (only return if a valid string is unparseable)
	if counterparty.Website.String, err = counterparty.NormalizedWebsite(); err != nil {
		if !errors.Is(err, dberr.ErrNullString) {
			c.Error(err)
			c.JSON(http.StatusBadRequest, api.Error("invalid website url"))
			return
		}
	}

	// Execute the update
	if err = s.store.UpdateCounterparty(c.Request.Context(), counterparty, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.UpdateCounterparty()"},
	}); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		// TODO: handle other types of dberrors and constraints
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.CounterpartyUpdated)
		return
	}

	// Convert model back to an api response
	if out, err = api.NewCounterparty(counterparty, query); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "counterparty_update.html",
	})
}

func (s *Server) DeleteCounterparty(c *gin.Context) {
	var (
		err            error
		counterpartyID ulid.ULID
		counterparty   *models.Counterparty
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Retrieve the counterparty to validate the source
	if counterparty, err = s.store.RetrieveCounterparty(c.Request.Context(), counterpartyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// Check the source to make sure it is a user record
	if ok, _ := enum.CheckSource(counterparty.Source, enum.SourceUnknown, enum.SourceUserEntry); !ok {
		c.JSON(http.StatusForbidden, api.Error("this record cannot be edited"))
		return
	}

	if err = s.store.DeleteCounterparty(c.Request.Context(), counterpartyID, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.DeleteCounterparty()"},
	}); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.CounterpartyUpdated)
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     scene.Scene{"CounterpartyID": counterpartyID, "Source": counterparty.Source},
		HTMLName: "counterparty_delete.html",
	})
}

func (s *Server) CounterpartyQRCode(c *gin.Context) {
	var (
		err           error
		counterparty  *models.Counterparty
		travelAddress string
		qrc           *qrcode.QRCode
	)

	// Retrieve the counterparty from the database.
	if counterparty, err = s.RetrieveCounterparty(c); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not retrieve counterparty"))
		return
	}

	// Use the stored travel address or derive it from the endpoint.
	if counterparty.TravelAddress.Valid && counterparty.TravelAddress.String != "" {
		travelAddress = counterparty.TravelAddress.String
	} else if travelAddress, err = api.EndpointTravelAddress(counterparty.Endpoint, counterparty.Protocol); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not generate travel address"))
		return
	}

	if travelAddress == "" {
		c.JSON(http.StatusNotFound, api.Error("counterparty does not have a travel address"))
		return
	}

	if qrc, err = qrcode.New(travelAddress, qrcode.Medium); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not generate QR code"))
		return
	}

	buf := new(bytes.Buffer)
	if err = qrc.Write(512, buf); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not write QR code"))
		return
	}

	filename := counterparty.ID.String() + ".png"
	c.Header("Content-Disposition", "attachment; filename="+filename)
	c.Data(http.StatusOK, "image/png", buf.Bytes())
}

func (s *Server) ListCounterpartyTransfers(c *gin.Context) {
	var (
		err          error
		in           *api.TransactionListQuery
		counterparty *models.Counterparty
		page         *models.TransactionPage
		out          *api.TransactionsList
	)

	// Parse the URL parameters from the request.
	in = &api.TransactionListQuery{}
	if err = c.BindQuery(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse page query request"))
		return
	}

	// Validate the incoming parameters from the query.
	if err = in.Validate(); err != nil {
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// Retrieve counterparty from the database.
	if counterparty, err = s.RetrieveCounterparty(c); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not retrieve counterparty"))
		return
	}

	// Fetch transactions list from the database.
	if page, err = s.store.ListCounterpartyTransfers(c.Request.Context(), counterparty.ID, in.Query()); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process transactions list request"))
		return
	}

	// Convert the page into a transactions list object
	if out, err = api.NewTransactionList(page); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process transactions list request"))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "partials/counterparties/transfers.html",
		HTMLData: scene.New(c).WithAPIData(out),
	})
}

func (s *Server) ListContacts(c *gin.Context) {
	var (
		err            error
		in             *api.PageQuery
		counterpartyID ulid.ULID
		query          *models.PageInfo
		page           *models.ContactsPage
		out            *api.ContactList
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Parse the URL parameters from the input request
	in = &api.PageQuery{}
	if err = c.BindQuery(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse page query request"))
		return
	}

	// TODO: implement better pagination mechanism (with pagination tokens)

	// Fetch the list of contacts from the database
	if page, err = s.store.ListContacts(c.Request.Context(), counterpartyID, query); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process contacts list request"))
		return
	}

	// Convert the page into a contact list object
	if out, err = api.NewContactList(page); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not process contacts list request"))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "partials/counterparties/contacts.html",
		HTMLData: scene.New(c).WithAPIData(out).WithParent(counterpartyID),
	})
}

func (s *Server) CreateContact(c *gin.Context) {
	var (
		err            error
		in             *api.Contact
		counterpartyID ulid.ULID
		model          *models.Contact
		out            *api.Contact
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Parse the input from the POST request
	in = &api.Contact{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error("could not parse contact data"))
		return
	}

	if err = in.Validate(true); err != nil {
		c.JSON(http.StatusUnprocessableEntity, api.Error(err))
		return
	}

	// Convert the request into a database model
	if model, err = in.Model(nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusBadRequest, api.Error(err))
		return
	}

	// Associate the model with the counterparty
	model.CounterpartyID = counterpartyID

	// Contacts are changed in the same transaction that checks the counterparty source.
	var tx txn.Txn
	if tx, err = s.store.Begin(c.Request.Context(), nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}
	defer tx.Rollback()

	if !userCounterparty(c, tx, counterpartyID) {
		return
	}

	// Create the model in the database
	if err = tx.CreateContact(model, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.CreateContact()"},
	}); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return
		}

		// TODO: handle constraint violations
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if err = tx.Commit(); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// If this is an HTMX request, trigger the contact created event
	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.ContactCreated)
		return
	}

	// Convert the model back to an API response
	if out, err = api.NewContact(model); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.JSON(http.StatusCreated, out)
}

func (s *Server) ContactDetail(c *gin.Context) {
	var (
		err            error
		counterpartyID ulid.ULID
		contactID      ulid.ULID
		model          *models.Contact
		out            *api.Contact
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Parse the contactID passed in from the URL
	if contactID, err = ulid.Parse(c.Param("contactID")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("contact not found"))
		return
	}

	// Fetch the model from the database
	if model, err = s.store.RetrieveContact(c.Request.Context(), contactID, counterpartyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("contact or counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// Convert model into an API response
	if out, err = api.NewContact(model); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "partials/counterparties/contact_detail.html",
		HTMLData: scene.New(c).WithAPIData(out).WithParent(counterpartyID),
	})
}

func (s *Server) UpdateContact(c *gin.Context) {
	var (
		err            error
		counterpartyID ulid.ULID
		contactID      ulid.ULID
		in             *api.Contact
		model          *models.Contact
		out            *api.Contact
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Parse the contactID passed in from the URL
	if contactID, err = ulid.Parse(c.Param("contactID")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("contact not found"))
		return
	}

	// Parse contact data from the PUT request
	in = &api.Contact{}
	if err = c.BindJSON(in); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error("could not parse contact data"))
		return
	}

	// Sanity check the IDs of the update request
	if err = CheckIDMatch(in.ID, contactID); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if err = in.Validate(false); err != nil {
		c.JSON(http.StatusUnsupportedMediaType, api.Error(err))
		return
	}

	// Convert the contact request into a database model
	if model, err = in.Model(nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// Associate the counterprty ID with the model
	model.CounterpartyID = counterpartyID

	// Contacts are changed in the same transaction that checks the counterparty source.
	var tx txn.Txn
	if tx, err = s.store.Begin(c.Request.Context(), nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}
	defer tx.Rollback()

	if !userCounterparty(c, tx, counterpartyID) {
		return
	}

	// Update the model in the database (which will update the pointer).
	if err = tx.UpdateContact(model, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.UpdateContact()"},
	}); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("contact or counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if err = tx.Commit(); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// If this is an HTMX request, trigger the contact updated event
	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.ContactUpdated)
		return
	}

	// Convert the model back to an api response
	if out, err = api.NewContact(model); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	c.Negotiate(http.StatusOK, gin.Negotiate{
		Offered:  []string{binding.MIMEJSON, binding.MIMEHTML},
		Data:     out,
		HTMLName: "contact_update.html",
	})
}

func (s *Server) DeleteContact(c *gin.Context) {
	var (
		err            error
		counterpartyID ulid.ULID
		contactID      ulid.ULID
	)

	// Parse the counterpartyID passed in from the URL
	if counterpartyID, err = ulid.Parse(c.Param("id")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
		return
	}

	// Parse the contactID passed in from the URL
	if contactID, err = ulid.Parse(c.Param("contactID")); err != nil {
		c.JSON(http.StatusNotFound, api.Error("contact not found"))
		return
	}

	// Contacts are changed in the same transaction that checks the counterparty source.
	var tx txn.Txn
	if tx, err = s.store.Begin(c.Request.Context(), nil); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}
	defer tx.Rollback()

	if !userCounterparty(c, tx, counterpartyID) {
		return
	}

	// Delete the contact from the database
	if err = tx.DeleteContact(contactID, counterpartyID, &models.ComplianceAuditLog{
		ChangeNotes: sql.NullString{Valid: true, String: "Server.DeleteContact()"},
	}); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("contact or counterparty not found"))
			return
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	if err = tx.Commit(); err != nil {
		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return
	}

	// If this is an HTMX request, trigger the contact deleted event
	if htmx.IsHTMXRequest(c) {
		htmx.Trigger(c, htmx.ContactDeleted)
		return
	}

	c.JSON(http.StatusOK, api.Reply{Success: true})
}

// Contacts can only be changed on user created counterparties; the contacts of GDS and
// Daybreak counterparties are managed by their sync. Writes the error response and
// returns false if the counterparty does not exist or is not a user record.
func userCounterparty(c *gin.Context, tx txn.Txn, counterpartyID ulid.ULID) bool {
	counterparty, err := tx.RetrieveCounterparty(counterpartyID)
	if err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			c.JSON(http.StatusNotFound, api.Error("counterparty not found"))
			return false
		}

		c.Error(err)
		c.JSON(http.StatusInternalServerError, api.Error(err))
		return false
	}

	if ok, _ := enum.CheckSource(counterparty.Source, enum.SourceUnknown, enum.SourceUserEntry); !ok {
		c.JSON(http.StatusConflict, api.Error(ErrReadOnlyContacts))
		return false
	}
	return true
}
