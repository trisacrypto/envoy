package daybreak_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/audit"
	"github.com/trisacrypto/envoy/pkg/daybreak"
	"github.com/trisacrypto/envoy/pkg/enum"
	"github.com/trisacrypto/envoy/pkg/store"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/envoy/pkg/store/txn"
	"github.com/trisacrypto/envoy/pkg/trisa/keychain"
	"github.com/trisacrypto/trisa/pkg/ivms101"
	"github.com/trisacrypto/trisa/pkg/trisa/keys"
	"github.com/trisacrypto/trisa/pkg/trust"
	"go.rtnl.ai/ulid"
	"google.golang.org/protobuf/proto"
)

var created = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func TestUpsertInsert(t *testing.T) {
	t.Run("Company", func(t *testing.T) {
		db := openStore(t)
		company := newCompany("Example.COM")
		company.LEI = "5493001KJTIIGC8Y1R12"
		company.Website = "example.com"
		company.Country = "US"
		company.BusinessCategory = "PRIVATE_ORGANIZATION"
		company.VASPCategories = []string{"Exchange", "DEX"}
		company.VerifiedOn = created.Add(time.Hour)
		company.IVMS101 = json.RawMessage("null")

		// The second contact was created first in Daybreak.
		second := newContact(company, "Second@Example.com", 2*time.Minute)
		first := newContact(company, "first@example.com", time.Minute)

		state, err := daybreak.ApplyChanges(context.Background(), db, []*daybreak.Company{company}, []*daybreak.Contact{second, first})
		require.NoError(t, err, "expected the company to be inserted")
		requireCounts(t, state, 3, 0, 0, 0)

		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, enum.SourceDaybreak, counterparty.Source, "expected a daybreak counterparty")
		require.Equal(t, enum.ProtocolSunrise, counterparty.Protocol, "expected a sunrise counterparty")
		require.Equal(t, models.DaybreakDirectory, counterparty.RegisteredDirectory.String, "expected the daybreak registered directory")
		require.Equal(t, company.ID.String(), counterparty.DirectoryID.String, "expected the company uuid as the directory id")
		require.Equal(t, "example.com", counterparty.CommonName, "expected the lowercase domain as the common name")
		require.Equal(t, "mailto:first@example.com", counterparty.Endpoint, "expected the email of the first contact as the endpoint")
		require.Equal(t, company.Name, counterparty.Name, "expected the company name")
		require.Equal(t, "https://example.com", counterparty.Website.String, "expected the normalized website")
		require.Equal(t, "US", counterparty.Country.String, "expected the country")
		require.Equal(t, "PRIVATE_ORGANIZATION", counterparty.BusinessCategory.String, "expected the business category")
		require.Equal(t, models.VASPCategories{"Exchange", "DEX"}, counterparty.VASPCategories, "expected the vasp categories")
		require.True(t, counterparty.VerifiedOn.Time.Equal(company.VerifiedOn), "expected the verified on time")
		require.Equal(t, company.LEI, counterparty.LEI.String, "expected the lei")
		requireNoIVMS101(t, counterparty, "expected a null ivms101 record not to be stored")

		contacts, err := counterparty.Contacts()
		require.NoError(t, err, "expected the contacts of the counterparty")
		require.Len(t, contacts, 2, "expected both contacts to be inserted")
		for _, contact := range contacts {
			require.True(t, contact.DaybreakID.Valid, "expected the contacts to be linked to daybreak")
			require.Contains(t, []string{"first@example.com", "second@example.com"}, contact.Email, "expected lowercase email addresses")
		}
	})

	t.Run("EmptyFields", func(t *testing.T) {
		db := openStore(t)
		company := newCompany("")
		contact := newContact(company, "compliance@no-domain.example", 0)

		state, err := daybreak.ApplyChanges(context.Background(), db, []*daybreak.Company{company}, []*daybreak.Contact{contact})
		require.NoError(t, err, "expected the company to be inserted")
		requireCounts(t, state, 2, 0, 0, 0)

		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, "no-domain.example", counterparty.CommonName, "expected the domain of the contact as the common name")
		require.False(t, counterparty.LEI.Valid, "expected no lei")
		require.False(t, counterparty.Website.Valid, "expected no website")
		require.False(t, counterparty.VerifiedOn.Valid, "expected no verified on time")
	})

	t.Run("IVMS101", func(t *testing.T) {
		db := openStore(t)

		person := &ivms101.LegalPerson{
			Name: &ivms101.LegalPersonName{
				NameIdentifiers: []*ivms101.LegalPersonNameId{
					{LegalPersonName: "Example VASP", LegalPersonNameIdentifierType: ivms101.LegalPersonLegal},
				},
			},
			CountryOfRegistration: "US",
		}
		data, err := json.Marshal(person)
		require.NoError(t, err, "could not marshal ivms101 fixture")

		valid := newCompany("valid.example")
		valid.IVMS101 = data
		invalid := newCompany("invalid.example")
		invalid.IVMS101 = json.RawMessage(`{"name": 42}`)

		_, err = daybreak.ApplyChanges(context.Background(), db,
			[]*daybreak.Company{valid, invalid},
			[]*daybreak.Contact{newContact(valid, "a@valid.example", 0), newContact(invalid, "a@invalid.example", 0)},
		)
		require.NoError(t, err, "expected an invalid ivms101 record not to stop the sync")

		counterparty := retrieveDaybreak(t, db, valid.ID)
		require.NotNil(t, counterparty.IVMSRecord, "expected the ivms101 record to be stored")
		require.Equal(t, "Example VASP", counterparty.IVMSRecord.Name.NameIdentifiers[0].LegalPersonName, "expected the ivms101 legal person")

		counterparty = retrieveDaybreak(t, db, invalid.ID)
		requireNoIVMS101(t, counterparty, "expected an invalid ivms101 record not to be stored")
	})

	t.Run("NoContacts", func(t *testing.T) {
		db := openStore(t)
		company := newCompany("example.com")

		state, err := daybreak.ApplyChanges(context.Background(), db, []*daybreak.Company{company}, nil)
		require.NoError(t, err, "expected the company to be skipped")
		requireCounts(t, state, 0, 0, 0, 1)
		requireNoDaybreak(t, db, company.ID)
	})
}

func TestUpsertUpdate(t *testing.T) {
	t.Run("Company", func(t *testing.T) {
		db := openStore(t)
		company := newCompany("example.com")
		contact := newContact(company, "compliance@example.com", 0)
		applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{contact})
		original := retrieveDaybreak(t, db, company.ID)

		company.Name = "Renamed VASP"
		company.Domain = "renamed.example"
		contact.Role = "Chief Compliance Officer"

		state := applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{contact})
		requireCounts(t, state, 0, 2, 0, 0)

		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, original.ID, counterparty.ID, "expected the same counterparty to be updated")
		require.Equal(t, "Renamed VASP", counterparty.Name, "expected the name to be updated")
		require.Equal(t, "renamed.example", counterparty.CommonName, "expected the common name to be updated")

		contacts, _ := counterparty.Contacts()
		require.Len(t, contacts, 1, "expected the contact to be updated, not inserted")
		require.Equal(t, "Chief Compliance Officer", contacts[0].Role, "expected the contact to be updated")
	})

	t.Run("CompanyWithoutContacts", func(t *testing.T) {
		// A company that changed without its contacts keeps its contacts.
		db := openStore(t)
		company := newCompany("example.com")
		applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{newContact(company, "compliance@example.com", 0)})

		company.Name = "Renamed VASP"
		state := applyChanges(t, db, []*daybreak.Company{company}, nil)
		requireCounts(t, state, 0, 1, 0, 0)

		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, "Renamed VASP", counterparty.Name, "expected the name to be updated")
		require.Equal(t, "mailto:compliance@example.com", counterparty.Endpoint, "expected the endpoint to be kept")
	})

	t.Run("PrimaryContact", func(t *testing.T) {
		db := openStore(t)
		company := newCompany("example.com")
		first := newContact(company, "first@example.com", 0)
		second := newContact(company, "second@example.com", time.Minute)
		applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{first, second})

		// Mark the second contact as primary.
		inTx(t, db, func(tx txn.Txn) {
			contact, err := tx.RetrieveDaybreakContact(second.ID)
			require.NoError(t, err, "could not retrieve contact")
			contact.IsPrimary = true
			require.NoError(t, tx.UpdateDaybreakContact(contact, &models.ComplianceAuditLog{}), "could not mark the contact as primary")
		})

		applyChanges(t, db, []*daybreak.Company{company}, nil)
		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, "mailto:second@example.com", counterparty.Endpoint, "expected the email of the primary contact as the endpoint")
	})

	t.Run("LinkImportedContacts", func(t *testing.T) {
		// Counterparties created by daybreak:import have contacts that are not linked.
		db := openStore(t)
		company := newCompany("example.com")
		imported := &models.Counterparty{
			Source:              enum.SourceDaybreak,
			RegisteredDirectory: sql.NullString{String: models.DaybreakDirectory, Valid: true},
			DirectoryID:         sql.NullString{String: company.ID.String(), Valid: true},
			Protocol:            enum.ProtocolSunrise,
			CommonName:          "example.com",
			Endpoint:            "mailto:compliance@example.com",
			Name:                "Imported VASP",
		}
		imported.SetContacts([]*models.Contact{{Name: "Compliance", Email: "compliance@example.com"}})
		require.NoError(t, db.CreateCounterparty(context.Background(), imported, &models.ComplianceAuditLog{}), "could not create imported counterparty")
		importedContacts, _ := imported.Contacts()

		contact := newContact(company, "Compliance@Example.com", 0)
		state := applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{contact})
		requireCounts(t, state, 0, 2, 0, 0)

		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, imported.ID, counterparty.ID, "expected the imported counterparty to be updated")

		contacts, _ := counterparty.Contacts()
		require.Len(t, contacts, 1, "expected the imported contact to be linked, not duplicated")
		require.Equal(t, importedContacts[0].ID, contacts[0].ID, "expected the imported contact to be linked")
		require.Equal(t, uuid.NullUUID{UUID: contact.ID, Valid: true}, contacts[0].DaybreakID, "expected the daybreak id of the contact")
	})

	t.Run("ContactMoved", func(t *testing.T) {
		db := openStore(t)
		a, b := newCompany("a.example"), newCompany("b.example")
		contact := newContact(a, "moves@a.example", 0)
		applyChanges(t, db, []*daybreak.Company{a, b}, []*daybreak.Contact{contact, newContact(a, "stays@a.example", time.Minute), newContact(b, "b@b.example", 0)})

		contact.CompanyID = b.ID
		state := applyChanges(t, db, []*daybreak.Company{b}, []*daybreak.Contact{contact})
		requireCounts(t, state, 1, 1, 1, 0)

		contacts, _ := retrieveDaybreak(t, db, a.ID).Contacts()
		require.Len(t, contacts, 1, "expected the contact to be removed from the first company")

		contacts, _ = retrieveDaybreak(t, db, b.ID).Contacts()
		require.Len(t, contacts, 2, "expected the contact to be added to the second company")
	})
}

func TestUpsertSkipped(t *testing.T) {
	t.Run("Overridden", func(t *testing.T) {
		db := openStore(t)
		user := createUserCounterparty(t, db, "user.example", "")
		company := newCompany("example.com")
		inTx(t, db, func(tx txn.Txn) {
			require.NoError(t, tx.CreateDaybreakOverride(&models.DaybreakOverride{DaybreakID: company.ID, CounterpartyID: user.ID, Reason: models.OverrideCloned}), "could not create override")
		})

		state := applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{newContact(company, "a@example.com", 0)})
		requireCounts(t, state, 0, 0, 0, 1)
		requireNoDaybreak(t, db, company.ID)
	})

	t.Run("Conflicts", func(t *testing.T) {
		tests := []struct {
			name   string
			domain string
			lei    string
		}{
			{"LEI", "other.example", "5493001KJTIIGC8Y1R12"},
			{"Domain", "example.com", ""},
			{"DomainCase", "Example.com", ""},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				db := openStore(t)
				user := createUserCounterparty(t, db, "example.com", "5493001KJTIIGC8Y1R12")

				company := newCompany(tc.domain)
				company.LEI = tc.lei
				state := applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{newContact(company, "a@daybreak.example", 0)})
				requireCounts(t, state, 0, 0, 0, 1)
				requireNoDaybreak(t, db, company.ID)

				inTx(t, db, func(tx txn.Txn) {
					override, err := tx.RetrieveDaybreakOverride(company.ID)
					require.NoError(t, err, "expected an override for the conflicting company")
					require.Equal(t, user.ID, override.CounterpartyID, "expected the user record to replace the company")
					require.Equal(t, models.OverrideConflict, override.Reason, "expected a conflict override")
				})

				// The company is skipped by the next sync.
				state = applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{newContact(company, "a@daybreak.example", 0)})
				requireCounts(t, state, 0, 0, 0, 1)
			})
		}
	})

	t.Run("SameDomainDaybreak", func(t *testing.T) {
		// Two daybreak companies with the same domain are not conflicts.
		db := openStore(t)
		a, b := newCompany("example.com"), newCompany("example.com")
		state := applyChanges(t, db, []*daybreak.Company{a, b}, []*daybreak.Contact{newContact(a, "a@example.com", 0), newContact(b, "b@example.com", 0)})
		requireCounts(t, state, 4, 0, 0, 0)
	})

	t.Run("ContactEmailTaken", func(t *testing.T) {
		// Contact emails are unique, so a contact with the email of another
		// counterparty's contact is skipped and the endpoint uses the next contact.
		db := openStore(t)
		createUserCounterparty(t, db, "user.example", "", "taken@example.com")

		company := newCompany("example.com")
		state := applyChanges(t, db, []*daybreak.Company{company}, []*daybreak.Contact{
			newContact(company, "taken@example.com", 0),
			newContact(company, "free@example.com", time.Minute),
		})
		requireCounts(t, state, 2, 0, 0, 1)

		counterparty := retrieveDaybreak(t, db, company.ID)
		require.Equal(t, "mailto:free@example.com", counterparty.Endpoint, "expected the endpoint to be a contact of the counterparty")
	})
}

//===========================================================================
// Helpers
//===========================================================================

var useKeyChain sync.Once

// Open an empty SQLite store with all of the migrations applied. Audit logs are signed
// with the key fixture of the SQLite store tests.
func openStore(t *testing.T) store.Store {
	useKeyChain.Do(func() {
		sz, err := trust.NewSerializer(false)
		require.NoError(t, err, "could not create serializer")
		provider, err := sz.ReadFile(filepath.Join("..", "store", "sqlite", "testdata", "certs.pem"))
		require.NoError(t, err, "could not read audit key fixture")
		certs, err := keys.FromProvider(provider)
		require.NoError(t, err, "could not load audit key fixture")
		kc, err := keychain.New(keychain.WithCacheDuration(time.Hour), keychain.WithDefaultKey(certs))
		require.NoError(t, err, "could not create audit keychain")
		audit.UseKeyChain(kc)
	})

	db, err := store.Open("sqlite3:///" + filepath.Join(t.TempDir(), "daybreak.db"))
	require.NoError(t, err, "could not open sqlite store")
	t.Cleanup(func() { db.Close() })
	return db
}

func applyChanges(t *testing.T, db store.Store, companies []*daybreak.Company, contacts []*daybreak.Contact) *models.DaybreakSync {
	t.Helper()
	state, err := daybreak.ApplyChanges(context.Background(), db, companies, contacts)
	require.NoError(t, err, "expected the changes to be applied")
	return state
}

func inTx(t *testing.T, db store.Store, fn func(tx txn.Txn)) {
	t.Helper()
	ctx := audit.WithActor(context.Background(), []byte("test"), enum.ActorUser)
	tx, err := db.Begin(ctx, nil)
	require.NoError(t, err, "could not begin transaction")
	defer tx.Rollback()
	fn(tx)
	require.NoError(t, tx.Commit(), "could not commit transaction")
}

func retrieveDaybreak(t *testing.T, db store.Store, companyID uuid.UUID) (counterparty *models.Counterparty) {
	t.Helper()
	inTx(t, db, func(tx txn.Txn) {
		var err error
		counterparty, err = tx.RetrieveDaybreakCounterparty(companyID)
		require.NoError(t, err, "expected a daybreak counterparty for the company")
	})
	return counterparty
}

func requireNoDaybreak(t *testing.T, db store.Store, companyID uuid.UUID) {
	t.Helper()
	inTx(t, db, func(tx txn.Txn) {
		_, err := tx.RetrieveDaybreakCounterparty(companyID)
		require.Error(t, err, "expected no daybreak counterparty for the company")
	})
}

// The store scans a null ivms101 record into an empty legal person.
func requireNoIVMS101(t *testing.T, counterparty *models.Counterparty, msg string) {
	t.Helper()
	if counterparty.IVMSRecord != nil {
		require.Zero(t, proto.Size(counterparty.IVMSRecord), msg)
	}
}

func requireCounts(t *testing.T, state *models.DaybreakSync, inserted, updated, deleted, skipped int) {
	t.Helper()
	require.Equal(t,
		[]int{inserted, updated, deleted, skipped},
		[]int{state.Inserted, state.Updated, state.Deleted, state.Skipped},
		"expected the inserted, updated, deleted, and skipped counts",
	)
}

func createUserCounterparty(t *testing.T, db store.Store, domain, lei string, emails ...string) *models.Counterparty {
	t.Helper()
	if len(emails) == 0 {
		emails = []string{"compliance@" + domain}
	}

	counterparty := &models.Counterparty{
		Source:     enum.SourceUserEntry,
		Protocol:   enum.ProtocolSunrise,
		CommonName: domain,
		Endpoint:   "mailto:" + emails[0],
		Name:       "User VASP " + ulid.Make().String(),
		LEI:        sql.NullString{String: lei, Valid: lei != ""},
	}

	contacts := make([]*models.Contact, 0, len(emails))
	for _, email := range emails {
		contacts = append(contacts, &models.Contact{Name: "User Contact", Email: email})
	}
	counterparty.SetContacts(contacts)

	require.NoError(t, db.CreateCounterparty(context.Background(), counterparty, &models.ComplianceAuditLog{}), "could not create user counterparty")
	return counterparty
}

func newCompany(domain string) *daybreak.Company {
	return &daybreak.Company{
		ID:       uuid.New(),
		Domain:   domain,
		Name:     "Daybreak VASP " + domain,
		Created:  created,
		Modified: created,
	}
}

func newContact(company *daybreak.Company, email string, after time.Duration) *daybreak.Contact {
	return &daybreak.Contact{
		ID:        uuid.New(),
		Name:      "Daybreak Contact",
		Email:     email,
		Role:      "Compliance",
		CompanyID: company.ID,
		Created:   created.Add(after),
		Modified:  created.Add(after),
	}
}
