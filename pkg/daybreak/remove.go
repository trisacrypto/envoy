package daybreak

import (
	"errors"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"go.rtnl.ai/ulid"
)

// Remove the companies and contacts that were deleted from Daybreak. Removing a record
// that is not stored is not an error, since a record that was deleted during a sync
// is removed by that sync and listed as deleted again by the next sync.
//
// A counterparty that has transactions is not deleted; it is converted into a user
// record in place so that its transactions (and sunrise tokens) are kept. The
// override of a company that is replaced by a user record is deleted, but the user
// record is kept. Companies are removed before contacts since deleting a counterparty
// deletes its contacts and converting it unlinks its contacts from Daybreak.
func remove(tx txn.Txn, state *models.DaybreakSync, companies, contacts []uuid.UUID) (err error) {
	for _, companyID := range companies {
		if err = removeCompany(tx, state, companyID); err != nil {
			return err
		}
	}

	// Counterparties whose contacts were removed need a new endpoint if the removed
	// contact was the endpoint.
	changed := make(map[ulid.ULID]struct{})
	for _, contactID := range contacts {
		var counterpartyID ulid.ULID
		if counterpartyID, err = removeContact(tx, state, contactID); err != nil {
			return err
		}

		if !counterpartyID.IsZero() {
			changed[counterpartyID] = struct{}{}
		}
	}

	for counterpartyID := range changed {
		if err = updateEndpoint(tx, counterpartyID); err != nil {
			return err
		}
	}
	return nil
}

// Remove a company: delete its override if it is replaced by a user record, then
// delete its counterparty, or convert the counterparty into a user record if it has
// transactions.
func removeCompany(tx txn.Txn, state *models.DaybreakSync, companyID uuid.UUID) (err error) {
	logctx := log.With().Str("company_id", companyID.String()).Logger()

	if err = tx.DeleteDaybreakOverride(companyID); err == nil {
		logctx.Info().Msg("daybreak company that is replaced by a user record was deleted from daybreak")
	} else if !errors.Is(err, dberr.ErrNotFound) {
		return err
	}

	var counterparty *models.Counterparty
	if counterparty, err = tx.RetrieveDaybreakCounterparty(companyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			return nil
		}
		return err
	}

	if err = tx.DeleteDaybreak(counterparty.ID, false, syncNotes); err != nil {
		if !errors.Is(err, dberr.ErrDaybreakHasTxns) {
			return err
		}

		if err = tx.ConvertDaybreakCounterparty(counterparty.ID, syncNotes); err != nil {
			return err
		}

		logctx.Warn().Str("counterparty_id", counterparty.ID.String()).Msg("daybreak company was deleted but has transactions: converted to a user record")
		state.Updated++
		return nil
	}

	state.Deleted++
	return nil
}

// Remove a contact, returning the ID of its counterparty (or zero if the contact is
// not stored).
func removeContact(tx txn.Txn, state *models.DaybreakSync, contactID uuid.UUID) (_ ulid.ULID, err error) {
	var contact *models.Contact
	if contact, err = tx.RetrieveDaybreakContact(contactID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			return ulid.Zero, nil
		}
		return ulid.Zero, err
	}

	if err = tx.DeleteContact(contact.ID, contact.CounterpartyID, syncNotes); err != nil {
		return ulid.Zero, err
	}

	state.Deleted++
	return contact.CounterpartyID, nil
}

// Update the endpoint of a counterparty after its contacts were removed. If the
// counterparty has no contacts left, it keeps its endpoint until Daybreak adds a
// contact or deletes the company.
func updateEndpoint(tx txn.Txn, counterpartyID ulid.ULID) (err error) {
	var counterparty *models.Counterparty
	if counterparty, err = tx.RetrieveCounterparty(counterpartyID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			return nil
		}
		return err
	}

	endpoint := counterparty.Endpoint
	if err = setEndpoint(tx, counterparty); err != nil {
		return err
	}

	if counterparty.Endpoint == endpoint {
		return nil
	}
	return tx.UpdateCounterparty(counterparty, syncNotes)
}
