package daybreak

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/trisacrypto/envoy/pkg/enum"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"github.com/trisacrypto/trisa/pkg/ivms101"
)

// The change notes of the compliance audit logs for changes made by the sync.
var syncNotes = &models.ComplianceAuditLog{ChangeNotes: sql.NullString{String: "daybreak.Sync", Valid: true}}

// Insert or update the companies and their contacts. Companies that are replaced by a
// user record (overrides) are skipped. The counts of the sync state are incremented
// for every counterparty and contact that is inserted, updated, or skipped.
func upsert(tx txn.Txn, state *models.DaybreakSync, companies []*Company, contacts []*Contact) (err error) {
	var overrides []*models.DaybreakOverride
	if overrides, err = tx.ListDaybreakOverrides(); err != nil {
		return err
	}

	overridden := make(map[uuid.UUID]struct{}, len(overrides))
	for _, override := range overrides {
		overridden[override.DaybreakID] = struct{}{}
	}

	byCompany := make(map[uuid.UUID][]*Contact)
	for _, contact := range contacts {
		byCompany[contact.CompanyID] = append(byCompany[contact.CompanyID], contact)
	}

	for _, company := range companies {
		if _, ok := overridden[company.ID]; ok {
			log.Debug().Str("company_id", company.ID.String()).Msg("skipping daybreak company that is replaced by a user record")
			state.Skipped++
			continue
		}

		if err = upsertCompany(tx, state, company, byCompany[company.ID]); err != nil {
			return fmt.Errorf("could not sync daybreak company %s: %w", company.ID, err)
		}
	}
	return nil
}

// Insert or update a company and its contacts.
func upsertCompany(tx txn.Txn, state *models.DaybreakSync, company *Company, contacts []*Contact) (err error) {
	var counterparty *models.Counterparty
	if counterparty, err = tx.RetrieveDaybreakCounterparty(company.ID); err != nil {
		if errors.Is(err, dberr.ErrNotFound) {
			return insertCompany(tx, state, company, contacts)
		}
		return err
	}

	// Update the counterparty after its contacts so that the endpoint is the email of
	// the primary or first contact once the contacts are applied.
	updateCounterparty(counterparty, company)
	if err = upsertContacts(tx, state, counterparty, contacts); err != nil {
		return err
	}

	if err = setEndpoint(tx, counterparty); err != nil {
		return err
	}

	if err = tx.UpdateCounterparty(counterparty, syncNotes); err != nil {
		return err
	}

	state.Updated++
	return nil
}

// Insert a new company and its contacts. A company without contacts is skipped
// because a sunrise counterparty needs an email address to send messages to. A
// company that matches a record that is not managed by the sync is not inserted;
// instead an override is created so that the user can decide which record to keep.
func insertCompany(tx txn.Txn, state *models.DaybreakSync, company *Company, contacts []*Contact) (err error) {
	logctx := log.With().Str("company_id", company.ID.String()).Str("name", company.Name).Logger()

	if len(contacts) == 0 {
		logctx.Warn().Msg("skipping daybreak company without contacts")
		state.Skipped++
		return nil
	}

	var conflict *models.Counterparty
	if conflict, err = findConflict(tx, company); err != nil {
		if errors.Is(err, dberr.ErrAmbiguous) {
			logctx.Warn().Msg("skipping daybreak company that matches more than one counterparty")
			state.Skipped++
			return nil
		}
		return err
	}

	if conflict != nil {
		if err = tx.CreateDaybreakOverride(&models.DaybreakOverride{
			DaybreakID:     company.ID,
			CounterpartyID: conflict.ID,
			Reason:         models.OverrideConflict,
		}); err != nil {
			return err
		}

		logctx.Info().Str("counterparty_id", conflict.ID.String()).Msg("daybreak company is replaced by an existing counterparty")
		state.Skipped++
		return nil
	}

	// The endpoint is the first contact until the contacts are created.
	slices.SortStableFunc(contacts, func(a, b *Contact) int { return a.Created.Compare(b.Created) })
	counterparty := &models.Counterparty{
		Source:              enum.SourceDaybreak,
		RegisteredDirectory: sql.NullString{String: models.DaybreakDirectory, Valid: true},
		DirectoryID:         sql.NullString{String: company.ID.String(), Valid: true},
		Protocol:            enum.ProtocolSunrise,
		Endpoint:            mailto(contacts[0].Email),
	}
	updateCounterparty(counterparty, company)

	if err = tx.CreateCounterparty(counterparty, syncNotes); err != nil {
		if errors.Is(err, dberr.ErrAlreadyExists) {
			logctx.Warn().Err(err).Msg("skipping daybreak company that conflicts with an existing counterparty")
			state.Skipped++
			return nil
		}
		return err
	}
	state.Inserted++

	if err = upsertContacts(tx, state, counterparty, contacts); err != nil {
		return err
	}

	// Update the endpoint if the first contact was not created.
	endpoint := counterparty.Endpoint
	if err = setEndpoint(tx, counterparty); err != nil {
		return err
	}

	if counterparty.Endpoint != endpoint {
		return tx.UpdateCounterparty(counterparty, syncNotes)
	}
	return nil
}

// Returns the counterparty that is not managed by the sync and has the LEI or the
// domain of the company, or nil if there is no such counterparty.
func findConflict(tx txn.Txn, company *Company) (_ *models.Counterparty, err error) {
	lookups := []struct{ field, value string }{
		{models.FieldLEI, strings.TrimSpace(company.LEI)},
		{models.FieldCommonName, strings.ToLower(strings.TrimSpace(company.Domain))},
	}

	for _, lookup := range lookups {
		if lookup.value == "" {
			continue
		}

		var counterparty *models.Counterparty
		if counterparty, err = tx.LookupCounterparty(lookup.field, lookup.value); err != nil {
			if errors.Is(err, dberr.ErrNotFound) {
				continue
			}
			return nil, err
		}

		// Daybreak counterparties for other companies are not conflicts.
		if counterparty.Source != enum.SourceDaybreak {
			return counterparty, nil
		}
	}
	return nil, nil
}

// Insert or update the contacts of a company. A contact is matched by its Daybreak ID
// and then by its email address to link the contacts of counterparties created by
// daybreak:import. Contact email addresses are unique, so a contact with the email
// address of a contact of another counterparty is skipped.
func upsertContacts(tx txn.Txn, state *models.DaybreakSync, counterparty *models.Counterparty, contacts []*Contact) (err error) {
	// Unlinked contacts of the counterparty by email address.
	local, _ := counterparty.Contacts()
	byEmail := make(map[string]*models.Contact, len(local))
	for _, contact := range local {
		if !contact.DaybreakID.Valid {
			byEmail[strings.ToLower(contact.Email)] = contact
		}
	}

	slices.SortStableFunc(contacts, func(a, b *Contact) int { return a.Created.Compare(b.Created) })
	for _, contact := range contacts {
		email := strings.ToLower(strings.TrimSpace(contact.Email))
		logctx := log.With().Str("company_id", contact.CompanyID.String()).Str("contact_id", contact.ID.String()).Logger()

		var model *models.Contact
		if model, err = tx.RetrieveDaybreakContact(contact.ID); err != nil {
			if !errors.Is(err, dberr.ErrNotFound) {
				return err
			}
			model = byEmail[email]
		}

		// A contact that moved to another company is recreated for the new company.
		if model != nil && model.CounterpartyID != counterparty.ID {
			if err = tx.DeleteContact(model.ID, model.CounterpartyID, syncNotes); err != nil {
				return err
			}
			state.Deleted++
			model = nil
		}

		if model == nil {
			model = &models.Contact{
				Name:           contact.Name,
				Email:          email,
				Role:           contact.Role,
				CounterpartyID: counterparty.ID,
				DaybreakID:     uuid.NullUUID{UUID: contact.ID, Valid: true},
			}

			if err = tx.CreateContact(model, syncNotes); err != nil {
				if errors.Is(err, dberr.ErrAlreadyExists) {
					logctx.Warn().Msg("skipping daybreak contact with the email address of another contact")
					state.Skipped++
					continue
				}
				return err
			}

			state.Inserted++
			continue
		}

		model.Name = contact.Name
		model.Email = email
		model.Role = contact.Role
		model.DaybreakID = uuid.NullUUID{UUID: contact.ID, Valid: true}

		if err = tx.UpdateDaybreakContact(model, syncNotes); err != nil {
			if errors.Is(err, dberr.ErrAlreadyExists) {
				logctx.Warn().Msg("skipping daybreak contact with the email address of another contact")
				state.Skipped++
				continue
			}
			return err
		}
		state.Updated++
	}
	return nil
}

// Set the endpoint of the counterparty to the email address of its primary contact,
// or its first contact if no contact is primary. The endpoint is not changed if the
// counterparty has no contacts.
func setEndpoint(tx txn.Txn, counterparty *models.Counterparty) (err error) {
	var page *models.ContactsPage
	if page, err = tx.ListContacts(counterparty, &models.PageInfo{}); err != nil {
		return err
	}

	if len(page.Contacts) == 0 {
		log.Warn().Str("counterparty_id", counterparty.ID.String()).Msg("daybreak counterparty has no contacts")
		return nil
	}

	contacts := slices.Clone(page.Contacts)
	slices.SortStableFunc(contacts, func(a, b *models.Contact) int {
		switch {
		case a.IsPrimary && !b.IsPrimary:
			return -1
		case b.IsPrimary && !a.IsPrimary:
			return 1
		default:
			return a.Created.Compare(b.Created)
		}
	})

	counterparty.Endpoint = mailto(contacts[0].Email)
	if counterparty.CommonName == "" {
		counterparty.CommonName = emailDomain(contacts[0].Email)
	}
	return nil
}

// Set the fields of the counterparty that are managed by Daybreak.
func updateCounterparty(counterparty *models.Counterparty, company *Company) {
	counterparty.Name = company.Name
	counterparty.CommonName = strings.ToLower(strings.TrimSpace(company.Domain))
	counterparty.Website = nullString(company.Website)
	counterparty.Country = nullString(company.Country)
	counterparty.BusinessCategory = nullString(company.BusinessCategory)
	counterparty.VASPCategories = models.VASPCategories(company.VASPCategories)
	counterparty.VerifiedOn = sql.NullTime{Time: company.VerifiedOn, Valid: !company.VerifiedOn.IsZero()}
	counterparty.LEI = nullString(company.LEI)
	counterparty.IVMSRecord = legalPerson(company)

	if website, err := counterparty.NormalizedWebsite(); err == nil {
		counterparty.Website.String = website
	}

	// Use the domain of the first contact if the company does not have a domain.
	if counterparty.CommonName == "" {
		counterparty.CommonName = emailDomain(strings.TrimPrefix(counterparty.Endpoint, "mailto:"))
	}
}

// Parse the IVMS101 legal person of the company; a missing, null, or invalid record
// is stored as nil so that it does not stop the sync.
func legalPerson(company *Company) *ivms101.LegalPerson {
	data := bytes.TrimSpace(company.IVMS101)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil
	}

	person := &ivms101.LegalPerson{}
	if err := json.Unmarshal(data, person); err != nil {
		log.Warn().Err(err).Str("company_id", company.ID.String()).Msg("could not parse daybreak company ivms101 record")
		return nil
	}
	return person
}

func mailto(email string) string {
	return "mailto:" + strings.ToLower(strings.TrimSpace(email))
}

func emailDomain(email string) string {
	if addr, err := mail.ParseAddress(email); err == nil {
		if _, domain, ok := strings.Cut(addr.Address, "@"); ok {
			return strings.ToLower(domain)
		}
	}
	return ""
}

func nullString(s string) sql.NullString {
	s = strings.TrimSpace(s)
	return sql.NullString{String: s, Valid: s != ""}
}
