package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/trisacrypto/envoy/pkg/enum"
	dberr "github.com/trisacrypto/envoy/pkg/store/errors"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"go.rtnl.ai/ulid"
)

//===========================================================================
// daybreak:import methods
// TODO: remove these in SC-42076
//===========================================================================

// ListDaybreak returns a map of all the daybreak counterparty sources in the database
// in order to match the directory ID to the internal database record ID.
func (s *Store) ListDaybreak(ctx context.Context) (out map[string]*models.CounterpartySourceInfo, err error) {
	var info []*models.CounterpartySourceInfo
	if info, err = s.ListCounterpartySourceInfo(ctx, enum.SourceDaybreak); err != nil {
		return nil, err
	}
	return convertSourceInfoToDaybreak(info), nil
}

// ListDaybreak returns a map of all the daybreak counterparty sources in the database
// in order to match the directory ID to the internal database record ID.
func (tx *Tx) ListDaybreak() (out map[string]*models.CounterpartySourceInfo, err error) {
	var info []*models.CounterpartySourceInfo
	if info, err = tx.ListCounterpartySourceInfo(enum.SourceDaybreak); err != nil {
		return nil, err
	}
	return convertSourceInfoToDaybreak(info), nil
}

// Shared functionality between Store and Tx ListDaybreak methods.
func convertSourceInfoToDaybreak(info []*models.CounterpartySourceInfo) (out map[string]*models.CounterpartySourceInfo) {
	out = make(map[string]*models.CounterpartySourceInfo, len(info))
	for _, src := range info {
		if src.DirectoryID.Valid {
			out[src.DirectoryID.String] = src
		} else {
			log.Warn().Str("id", src.ID.String()).Msg("daybreak counterparty missing directory ID and should be removed from database")
		}
	}
	return out
}

// Create the counterparty and any associated contacts in the database. If the
// counterparty already exists and it is a daybreak record, then the record will try to
// be fixed, otherwise an error will be returned; if a contact already exists associated
// with another counterparty, an error will be returned. The counterparty and all
// associated contacts will be created in a single transaction; if any contact fails to
// be created, the transaction will be rolled back and an error will be returned.
func (s *Store) CreateDaybreak(ctx context.Context, counterparty *models.Counterparty, auditLog *models.ComplianceAuditLog) (err error) {
	var tx *Tx
	if tx, err = s.BeginTx(ctx, nil); err != nil {
		return err
	}
	defer tx.Rollback()

	if err = tx.CreateDaybreak(counterparty, auditLog); err != nil {
		return err
	}

	return tx.Commit()
}

func (t *Tx) CreateDaybreak(counterparty *models.Counterparty, auditLog *models.ComplianceAuditLog) (err error) {
	if !counterparty.ID.IsZero() {
		return dberr.ErrNoIDOnCreate
	}

	// Create change notes
	notes := sql.NullString{Valid: true, String: "Store.CreateDaybreak()"}
	if auditLog.ChangeNotes.Valid {
		notes.String = auditLog.ChangeNotes.String + "-" + notes.String
	}

	// Create the counterparty and associated contacts.
	if err = t.CreateCounterparty(counterparty, &models.ComplianceAuditLog{ChangeNotes: notes}); err != nil {
		// If the counterparty is broken, then attempt to fix and try create again.
		if errors.Is(err, dberr.ErrAlreadyExists) {
			if cParty, cerr := t.LookupCounterparty("directory_id", counterparty.DirectoryID.String); cerr == nil {
				// Counterparty was found by the DirectoryID, see if it's supposed to be a "daybreak" based on the RegisteredDirectory
				// If so, it wasn't included in the source map; so the source must have been modified somehow.
				if cParty.RegisteredDirectory.Valid && cParty.RegisteredDirectory.String == models.DaybreakDirectory {
					counterparty.ID = cParty.ID
					if err = t.UpdateDaybreak(counterparty, auditLog); err != nil {
						log.Warn().Err(err).Str("directory_id", counterparty.DirectoryID.String).Msg("could not fix original daybreak counterparty")
					} else {
						// If no error occurred, then we fixed the original counterparty
						// Need to return here to short-circuit error handling
						log.Debug().Str("directory_id", counterparty.DirectoryID.String).Msg("fixed original counterparty that was not returned in source info (a rare edge case)")
						return nil
					}
				}
			} else {
				log.Warn().Err(cerr).Str("directory_id", counterparty.DirectoryID.String).Msg("could not lookup original counterparty to fix")
			}
		}

		return err
	}

	return nil
}

// Updates the counterparty and any associated contacts in the database. All of the
// contacts will be be created or updated in this transaction. If a contact already
// exists associated with another counterparty, then it will be updated to use this
// counterparty. If any contact fails to be created or updated, the transaction will
// be rolled back and an error will be returned.
func (s *Store) UpdateDaybreak(ctx context.Context, counterparty *models.Counterparty, auditLog *models.ComplianceAuditLog) (err error) {
	var tx *Tx
	if tx, err = s.BeginTx(ctx, nil); err != nil {
		return err
	}
	defer tx.Rollback()

	if err = tx.UpdateDaybreak(counterparty, auditLog); err != nil {
		return err
	}

	return tx.Commit()
}

func (t *Tx) UpdateDaybreak(counterparty *models.Counterparty, auditLog *models.ComplianceAuditLog) (err error) {
	if counterparty.ID.IsZero() {
		return dberr.ErrMissingID
	}

	// Create change notes
	notes := sql.NullString{Valid: true, String: "Store.UpdateDaybreak()"}
	if auditLog.ChangeNotes.Valid {
		notes.String = auditLog.ChangeNotes.String + "-" + notes.String
	}

	// Update the counterparty record
	if err = t.UpdateCounterparty(counterparty, &models.ComplianceAuditLog{ChangeNotes: notes}); err != nil {
		return err
	}

	// Retrieve the contacts currently in the DB
	var currContacts map[string]*models.Contact
	if currContacts, err = t.listMapCounterpartyContactsByEmail(counterparty.ID); err != nil {
		return err
	}

	// get the contacts off the incoming counterparty
	var contacts []*models.Contact
	if contacts, err = counterparty.Contacts(); err != nil {
		return err
	}

	// Update or create each contact
	for _, contact := range contacts {
		if contact.CounterpartyID.IsZero() {
			contact.CounterpartyID = counterparty.ID
		}

		if currContact, ok := currContacts[contact.Email]; ok {
			// Contact with this email is present in DB
			contact.ID = currContact.ID
			if err = t.UpdateContact(contact, &models.ComplianceAuditLog{ChangeNotes: notes}); err != nil {
				log.Warn().Err(err).Str("counterparty", counterparty.ID.String()).Str("contact", contact.Email).Msg("could not update contact when updating counterparty")
				return err
			}
		} else {
			// No Contact found with this email for this counterparty
			if !contact.ID.IsZero() {
				contact.ID = ulid.Zero
			}
			if err = t.CreateContact(contact, &models.ComplianceAuditLog{ChangeNotes: notes}); err != nil {
				if err == dberr.ErrAlreadyExists {
					// This email address is proboably associated with a contact for a different counterparty
					log.Warn().Err(err).Str("contact", contact.Email).Msg("contact is associated with two counterparties")
					return err
				} else {
					log.Warn().Err(err).Str("counterparty", counterparty.ID.String()).Str("contact", contact.Email).Msg("could not create contact when updating counterparty")
					return err
				}
			}
		}
	}

	return nil
}

// Deletes the counterparty and any associated contacts in the database, unless
// the counterparty has transactions associated with it. If `ignoreTxns` is `true`,
// then it will delete the counterparty and contacts without checking for associated
// transactions. This function will return the `errors.ErrDaybreakHasTxns` error
// if trying to delete a Daybreak Counterparty with transactions associated to
// it in the database when `ignoreTxns` is not `true`. This function will only
// delete Counterparties with `source='daybreak'`.
func (s *Store) DeleteDaybreak(ctx context.Context, counterpartyID ulid.ULID, ignoreTxns bool, auditLog *models.ComplianceAuditLog) (err error) {
	var tx *Tx
	if tx, err = s.BeginTx(ctx, nil); err != nil {
		return err
	}
	defer tx.Rollback()

	if err = tx.DeleteDaybreak(counterpartyID, ignoreTxns, auditLog); err != nil {
		return err
	}

	return tx.Commit()
}

func (t *Tx) DeleteDaybreak(counterpartyID ulid.ULID, ignoreTxns bool, auditLog *models.ComplianceAuditLog) (err error) {
	if ignoreTxns {
		if err = t.deleteDaybreakCounterparty(counterpartyID, auditLog); err != nil {
			log.Warn().Str("counterparty_id", counterpartyID.String()).Msg("error when deleting daybreak counterparty")
			return err
		}
	} else {
		if err = t.deleteDaybreakCounterpartyUnlessHasTxns(counterpartyID, auditLog); err != nil {
			log.Warn().Str("counterparty_id", counterpartyID.String()).Msg("error when deleting daybreak counterparty")
			return err
		}
	}
	return nil
}

const deleteDaybreakCounterpartySQL = "DELETE FROM counterparties WHERE id=:id AND source='daybreak'"

// Delete a Daybreak Counterparty. This function will only delete Counterparties
// with `source='daybreak'`.
func (t *Tx) deleteDaybreakCounterparty(counterpartyID ulid.ULID, auditLog *models.ComplianceAuditLog) (err error) {
	var result sql.Result
	if result, err = t.tx.Exec(deleteDaybreakCounterpartySQL, sql.Named("id", counterpartyID)); err != nil {
		return dbe(err)
	} else if nRows, _ := result.RowsAffected(); nRows == 0 {
		return dberr.ErrNotFound
	}

	// Create ChangeNotes
	notes := sql.NullString{Valid: true, String: "Tx.deleteDaybreakCounterparty()"}
	if auditLog.ChangeNotes.Valid {
		notes.String = auditLog.ChangeNotes.String + "-" + notes.String
	}

	// Fill the audit log and create it
	actorID, actorType := t.GetActor()
	if err := t.CreateComplianceAuditLog(&models.ComplianceAuditLog{
		ActorID:          actorID,
		ActorType:        actorType,
		ResourceID:       counterpartyID.Bytes(),
		ResourceType:     enum.ResourceCounterparty,
		ResourceModified: time.Now(),
		Action:           enum.ActionDelete,
		ChangeNotes:      notes,
	}); err != nil {
		return err
	}

	return nil
}

// Delete a Daybreak Counterparty unless it has transactions associated with it.
// This function will only delete Counterparties with `source='daybreak'`.
func (t *Tx) deleteDaybreakCounterpartyUnlessHasTxns(counterpartyID ulid.ULID, auditLog *models.ComplianceAuditLog) (err error) {
	if has, err := t.counterpartyHasTxns(counterpartyID); has || err != nil {
		if err != nil {
			return err
		}
		return dberr.ErrDaybreakHasTxns

	} else {
		return t.deleteDaybreakCounterparty(counterpartyID, auditLog)
	}
}

//###############
//### Helpers ###
//###############

const counterpartyHasTxnsSQL = "SELECT counterparty_id FROM transactions WHERE counterparty_id=:counterpartyId LIMIT 1"

// Returns `true` if the `counterpartyID` is associated with any transactions, otherwise `false`.
func (t *Tx) counterpartyHasTxns(counterpartyID ulid.ULID) (has bool, err error) {
	// Query
	var rows *sql.Rows
	if rows, err = t.tx.Query(counterpartyHasTxnsSQL, sql.Named("counterpartyId", counterpartyID)); err != nil {
		return true, dbe(err)
	}
	defer rows.Close()

	// `rows.Next()` returns `true` if there is a row, otherwise `false`
	hasTxns := rows.Next()

	return hasTxns, nil
}

// Returns a mapping of Contacts using their email as the keys; useful for comparing
// contacts we need to update/create in bulk imports of counterparties.
func (t *Tx) listMapCounterpartyContactsByEmail(counterpartyID ulid.ULID) (contacts map[string]*models.Contact, err error) {
	var rows *sql.Rows
	if rows, err = t.tx.Query(listContactsSQL, sql.Named("counterpartyID", counterpartyID)); err != nil {
		return nil, dbe(err)
	}
	defer rows.Close()

	contacts = make(map[string]*models.Contact)
	for rows.Next() {
		contact := &models.Contact{}
		if err = contact.Scan(rows); err != nil {
			return nil, err
		}

		contact.CounterpartyID = counterpartyID
		contacts[contact.Email] = contact
	}

	return contacts, nil
}

//===========================================================================
// Daybreak Sync State
//===========================================================================

const (
	retrieveDaybreakSyncSQL = "SELECT * FROM daybreak_sync WHERE id=1"
	updateDaybreakSyncSQL   = "INSERT INTO daybreak_sync (id, cursor, started, finished, result, error, inserted, updated, deleted, skipped, modified) VALUES (1, :cursor, :started, :finished, :result, :error, :inserted, :updated, :deleted, :skipped, :modified) ON CONFLICT (id) DO UPDATE SET cursor=excluded.cursor, started=excluded.started, finished=excluded.finished, result=excluded.result, error=excluded.error, inserted=excluded.inserted, updated=excluded.updated, deleted=excluded.deleted, skipped=excluded.skipped, modified=excluded.modified"
)

// Retrieve the state of the Daybreak sync; returns an empty state before the first sync.
func (t *Tx) RetrieveDaybreakSync() (state *models.DaybreakSync, err error) {
	state = &models.DaybreakSync{}
	if err = state.Scan(t.tx.QueryRow(retrieveDaybreakSyncSQL)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &models.DaybreakSync{}, nil
		}
		return nil, dbe(err)
	}
	return state, nil
}

// Create or update the single row state of the Daybreak sync.
func (t *Tx) UpdateDaybreakSync(state *models.DaybreakSync) (err error) {
	state.Modified = time.Now()
	if _, err = t.tx.Exec(updateDaybreakSyncSQL, state.Params()...); err != nil {
		return dbe(err)
	}
	return nil
}

//===========================================================================
// Daybreak Counterparties
//===========================================================================

const (
	listDaybreakCounterpartiesSQL   = "SELECT directory_id, id FROM counterparties WHERE source='daybreak' AND registered_directory=:directory AND directory_id IS NOT NULL"
	retrieveDaybreakCounterpartySQL = "SELECT * FROM counterparties WHERE source='daybreak' AND registered_directory=:directory AND directory_id=:directoryID"
	convertDaybreakCounterpartySQL  = "UPDATE counterparties SET source='user', registered_directory=NULL, directory_id=NULL, modified=:modified WHERE id=:id AND source='daybreak'"
	unlinkDaybreakContactsSQL       = "UPDATE contacts SET daybreak_id=NULL, modified=:modified WHERE counterparty_id=:counterpartyID AND daybreak_id IS NOT NULL"
)

// List the counterparty ID of every Daybreak counterparty by Daybreak company UUID.
// Counterparties whose directory ID is not a UUID are skipped with a warning.
func (t *Tx) ListDaybreakCounterparties() (out map[uuid.UUID]ulid.ULID, err error) {
	var rows *sql.Rows
	if rows, err = t.tx.Query(listDaybreakCounterpartiesSQL, sql.Named("directory", models.DaybreakDirectory)); err != nil {
		return nil, dbe(err)
	}
	defer rows.Close()

	out = make(map[uuid.UUID]ulid.ULID)
	for rows.Next() {
		var (
			directoryID    string
			counterpartyID ulid.ULID
			companyID      uuid.UUID
		)

		if err = rows.Scan(&directoryID, &counterpartyID); err != nil {
			return nil, err
		}

		if companyID, err = uuid.Parse(directoryID); err != nil {
			log.Warn().Str("counterparty_id", counterpartyID.String()).Str("directory_id", directoryID).Msg("daybreak counterparty directory id is not a uuid")
			continue
		}
		out[companyID] = counterpartyID
	}

	if err = rows.Err(); err != nil {
		return nil, dbe(err)
	}
	return out, nil
}

// Retrieve the Daybreak counterparty and its contacts by Daybreak company UUID.
func (t *Tx) RetrieveDaybreakCounterparty(companyID uuid.UUID) (counterparty *models.Counterparty, err error) {
	counterparty = &models.Counterparty{}
	if err = counterparty.Scan(t.tx.QueryRow(retrieveDaybreakCounterpartySQL, sql.Named("directory", models.DaybreakDirectory), sql.Named("directoryID", companyID.String()))); err != nil {
		return nil, dbe(err)
	}

	if err = t.listCounterpartyContacts(counterparty); err != nil {
		return nil, err
	}
	return counterparty, nil
}

// Convert a Daybreak counterparty into a user record in place, unlinking its contacts
// from Daybreak, so that its transactions and sunrise tokens are kept.
func (t *Tx) ConvertDaybreakCounterparty(counterpartyID ulid.ULID, auditLog *models.ComplianceAuditLog) (err error) {
	modified := time.Now()

	var result sql.Result
	if result, err = t.tx.Exec(convertDaybreakCounterpartySQL, sql.Named("id", counterpartyID), sql.Named("modified", modified)); err != nil {
		return dbe(err)
	} else if nRows, _ := result.RowsAffected(); nRows == 0 {
		return dberr.ErrNotFound
	}

	if _, err = t.tx.Exec(unlinkDaybreakContactsSQL, sql.Named("counterpartyID", counterpartyID), sql.Named("modified", modified)); err != nil {
		return dbe(err)
	}

	actorID, actorType := t.GetActor()
	return t.CreateComplianceAuditLog(&models.ComplianceAuditLog{
		ActorID:          actorID,
		ActorType:        actorType,
		ResourceID:       counterpartyID.Bytes(),
		ResourceType:     enum.ResourceCounterparty,
		ResourceModified: modified,
		Action:           enum.ActionUpdate,
		ChangeNotes:      auditNotes(auditLog, "Tx.ConvertDaybreakCounterparty()"),
	})
}

//===========================================================================
// Daybreak Contacts
//===========================================================================

const (
	listDaybreakContactsSQL    = "SELECT daybreak_id, id FROM contacts WHERE daybreak_id IS NOT NULL"
	retrieveDaybreakContactSQL = "SELECT * FROM contacts WHERE daybreak_id=:daybreakID"
	updateDaybreakContactSQL   = "UPDATE contacts SET name=:name, email=:email, role=:role, is_primary=:isPrimary, daybreak_id=:daybreakID, modified=:modified WHERE id=:id AND counterparty_id=:counterpartyID"
)

// List the contact ID of every Daybreak contact by Daybreak contact UUID.
func (t *Tx) ListDaybreakContacts() (out map[uuid.UUID]ulid.ULID, err error) {
	var rows *sql.Rows
	if rows, err = t.tx.Query(listDaybreakContactsSQL); err != nil {
		return nil, dbe(err)
	}
	defer rows.Close()

	out = make(map[uuid.UUID]ulid.ULID)
	for rows.Next() {
		var (
			daybreakID uuid.UUID
			contactID  ulid.ULID
		)

		if err = rows.Scan(&daybreakID, &contactID); err != nil {
			return nil, err
		}
		out[daybreakID] = contactID
	}

	if err = rows.Err(); err != nil {
		return nil, dbe(err)
	}
	return out, nil
}

// Retrieve a Daybreak contact by Daybreak contact UUID.
func (t *Tx) RetrieveDaybreakContact(contactID uuid.UUID) (contact *models.Contact, err error) {
	contact = &models.Contact{}
	if err = contact.Scan(t.tx.QueryRow(retrieveDaybreakContactSQL, sql.Named("daybreakID", contactID.String()))); err != nil {
		return nil, dbe(err)
	}
	return contact, nil
}

// Update a contact including its primary flag and Daybreak ID.
func (t *Tx) UpdateDaybreakContact(contact *models.Contact, auditLog *models.ComplianceAuditLog) (err error) {
	if contact.ID.IsZero() {
		return dberr.ErrMissingID
	}

	if contact.CounterpartyID.IsZero() {
		return dberr.ErrMissingReference
	}

	contact.Modified = time.Now()

	var result sql.Result
	if result, err = t.tx.Exec(updateDaybreakContactSQL, contact.Params()...); err != nil {
		return dbe(err)
	} else if nRows, _ := result.RowsAffected(); nRows == 0 {
		return dberr.ErrNotFound
	}

	actorID, actorType := t.GetActor()
	return t.CreateComplianceAuditLog(&models.ComplianceAuditLog{
		ActorID:          actorID,
		ActorType:        actorType,
		ResourceID:       contact.ID.Bytes(),
		ResourceType:     enum.ResourceContact,
		ResourceModified: contact.Modified,
		Action:           enum.ActionUpdate,
		ChangeNotes:      auditNotes(auditLog, "Tx.UpdateDaybreakContact()"),
	})
}

//===========================================================================
// Daybreak Overrides
//===========================================================================

const (
	listDaybreakOverridesSQL    = "SELECT * FROM daybreak_overrides ORDER BY created"
	retrieveDaybreakOverrideSQL = "SELECT * FROM daybreak_overrides WHERE daybreak_id=:daybreakID"
	createDaybreakOverrideSQL   = "INSERT INTO daybreak_overrides (daybreak_id, counterparty_id, reason, created, modified) VALUES (:daybreakID, :counterpartyID, :reason, :created, :modified)"
	deleteDaybreakOverrideSQL   = "DELETE FROM daybreak_overrides WHERE daybreak_id=:daybreakID"
)

// List the Daybreak companies that are replaced by a user record.
func (t *Tx) ListDaybreakOverrides() (out []*models.DaybreakOverride, err error) {
	var rows *sql.Rows
	if rows, err = t.tx.Query(listDaybreakOverridesSQL); err != nil {
		return nil, dbe(err)
	}
	defer rows.Close()

	out = make([]*models.DaybreakOverride, 0)
	for rows.Next() {
		override := &models.DaybreakOverride{}
		if err = override.Scan(rows); err != nil {
			return nil, err
		}
		out = append(out, override)
	}

	if err = rows.Err(); err != nil {
		return nil, dbe(err)
	}
	return out, nil
}

// Retrieve the override of a Daybreak company, if it is replaced by a user record.
func (t *Tx) RetrieveDaybreakOverride(companyID uuid.UUID) (override *models.DaybreakOverride, err error) {
	override = &models.DaybreakOverride{}
	if err = override.Scan(t.tx.QueryRow(retrieveDaybreakOverrideSQL, sql.Named("daybreakID", companyID.String()))); err != nil {
		return nil, dbe(err)
	}
	return override, nil
}

// Create an override so that the sync skips a Daybreak company.
func (t *Tx) CreateDaybreakOverride(override *models.DaybreakOverride) (err error) {
	if override.CounterpartyID.IsZero() {
		return dberr.ErrMissingReference
	}

	override.Created = time.Now()
	override.Modified = override.Created

	if _, err = t.tx.Exec(createDaybreakOverrideSQL, override.Params()...); err != nil {
		return dbe(err)
	}
	return nil
}

// Delete the override of a Daybreak company so that it is synced again.
func (t *Tx) DeleteDaybreakOverride(companyID uuid.UUID) (err error) {
	var result sql.Result
	if result, err = t.tx.Exec(deleteDaybreakOverrideSQL, sql.Named("daybreakID", companyID.String())); err != nil {
		return dbe(err)
	} else if nRows, _ := result.RowsAffected(); nRows == 0 {
		return dberr.ErrNotFound
	}
	return nil
}

// Appends the method to the change notes of the audit log (which may be nil).
func auditNotes(auditLog *models.ComplianceAuditLog, method string) sql.NullString {
	notes := sql.NullString{Valid: true, String: method}
	if auditLog != nil && auditLog.ChangeNotes.Valid {
		notes.String = auditLog.ChangeNotes.String + "-" + notes.String
	}
	return notes
}
