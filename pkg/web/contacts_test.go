package web_test

import (
	"net/http"

	"github.com/trisacrypto/envoy/pkg/enum"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/mock"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/web"
	"go.rtnl.ai/ulid"
)

// Contacts can only be changed on user created counterparties; the contacts of GDS and
// Daybreak counterparties are managed by their sync.
func (w *webTestSuite) TestContactCounterpartySource() {
	require := w.Require()
	manage := []string{"counterparties:view", "counterparties:manage"}
	counterpartyID, contactID := ulid.MakeSecure(), ulid.MakeSecure()
	contactsPath := "/v1/counterparties/" + counterpartyID.String() + "/contacts"
	contactPath := contactsPath + "/" + contactID.String()

	requests := []struct {
		name   string
		method string
		path   string
		body   string
		status int
	}{
		{"Create", http.MethodPost, contactsPath, `{"name": "Jane Doe", "email": "jane@example.com", "role": "Compliance"}`, http.StatusCreated},
		{"Update", http.MethodPut, contactPath, `{"id": "` + contactID.String() + `", "name": "Jane Doe", "email": "jane@example.com", "role": "Compliance"}`, http.StatusOK},
		{"Delete", http.MethodDelete, contactPath, "", http.StatusOK},
	}

	// Returns a mock transaction with a counterparty from the source (or no counterparty
	// if the source is unknown) that records if the contact was changed.
	setupTx := func(source enum.Source, changed *bool) *mock.Tx {
		tx := w.mockTx()
		tx.OnRetrieveCounterparty = func(id ulid.ULID) (*models.Counterparty, error) {
			if source == enum.SourceUnknown || id != counterpartyID {
				return nil, dberr.ErrNotFound
			}
			return &models.Counterparty{Model: models.Model{ID: counterpartyID}, Source: source, Protocol: enum.ProtocolSunrise}, nil
		}
		tx.OnCreateContact = func(*models.Contact, *models.ComplianceAuditLog) error { *changed = true; return nil }
		tx.OnUpdateContact = func(*models.Contact, *models.ComplianceAuditLog) error { *changed = true; return nil }
		tx.OnDeleteContact = func(any, any, *models.ComplianceAuditLog) error { *changed = true; return nil }
		return tx
	}

	for _, req := range requests {
		w.Run(req.name+"/User", func() {
			var changed bool
			tx := setupTx(enum.SourceUserEntry, &changed)

			rep, out := w.doRequest(req.method, req.path, req.body, manage, false)
			require.Equal(req.status, rep.StatusCode, "expected the contact of a user counterparty to be changed: %v", out)
			require.True(changed, "expected the contact to be changed")
			tx.AssertCommit(w.T())
		})

		for _, source := range []enum.Source{enum.SourceDirectorySync, enum.SourceDaybreak} {
			w.Run(req.name+"/"+source.String(), func() {
				var changed bool
				tx := setupTx(source, &changed)

				rep, out := w.doRequest(req.method, req.path, req.body, manage, false)
				require.Equal(http.StatusConflict, rep.StatusCode, "expected the contacts of a %s counterparty to be read-only", source)
				require.Equal(web.ErrReadOnlyContacts.Error(), out["error"], "expected the read-only contacts error")
				require.False(changed, "expected the contact not to be changed")
				tx.AssertNoCommit(w.T())
			})
		}

		w.Run(req.name+"/NotFound", func() {
			var changed bool
			tx := setupTx(enum.SourceUnknown, &changed)

			rep, out := w.doRequest(req.method, req.path, req.body, manage, false)
			require.Equal(http.StatusNotFound, rep.StatusCode, "expected a missing counterparty not to be found")
			require.Equal("counterparty not found", out["error"], "expected the counterparty not found error")
			require.False(changed, "expected the contact not to be changed")
			tx.AssertNoCommit(w.T())
		})
	}
}
