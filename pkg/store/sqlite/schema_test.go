package sqlite_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	db "github.com/trisacrypto/envoy/pkg/store/sqlite"

	"github.com/stretchr/testify/require"
)

func TestMigrations(t *testing.T) {
	migrations, err := db.Migrations()
	require.NoError(t, err, "should have been able to load migrations")
	require.GreaterOrEqual(t, len(migrations), 1, "wrong number of migrations, has a migration been added?")

	// The first three migrations should match our fixtures
	expected := []*db.Migration{
		{
			ID:   0,
			Name: "Migrations",
			Path: "0000_migrations.sql",
		},
		{
			ID:   1,
			Name: "Initial Schema",
			Path: "0001_initial_schema.sql",
		},
		{
			ID:   2,
			Name: "Authentication",
			Path: "0002_authentication.sql",
		},
		{
			ID:   3,
			Name: "Default Roles",
			Path: "0003_default_roles.sql",
		},
		{
			ID:   4,
			Name: "Secure Envelope Meta",
			Path: "0004_secure_envelope_meta.sql",
		},
		{
			ID:   5,
			Name: "Sunrise Tokens",
			Path: "0005_sunrise_tokens.sql",
		},
		{
			ID:   6,
			Name: "Archive Transactions",
			Path: "0006_archive_transactions.sql",
		},
		{
			ID:   7,
			Name: "Counterparty Lei",
			Path: "0007_counterparty_lei.sql",
		},
		{
			ID:   8,
			Name: "Reset Password Link",
			Path: "0008_reset_password_link.sql",
		},
		{
			ID:   9,
			Name: "Compliance Audit Log",
			Path: "0009_compliance_audit_log.sql",
		},
		{
			ID:   10,
			Name: "Counterparty Travel Address",
			Path: "0010_counterparty_travel_address.sql",
		},
		{
			ID:   11,
			Name: "User Email Nocase",
			Path: "0011_user_email_nocase.sql",
		},
		{
			ID:   12,
			Name: "Daybreak Sync",
			Path: "0012_daybreak_sync.sql",
		},
	}

	for i, migration := range migrations {
		if i > len(expected) {
			break
		}

		require.Equal(t, expected[i].ID, migration.ID)
		require.Equal(t, expected[i].Name, migration.Name)
		require.Equal(t, expected[i].Path, migration.Path)

		query, err := migration.SQL()
		require.NoError(t, err, "could not load SQL from the migration")
		require.NotEmpty(t, query, "no SQL was returned for the migration")
	}
}

// Applies all migrations up to (but not including) the target migration so that the
// target migration can be tested against data that was stored before it was applied.
func migrateBefore(t *testing.T, targetID int) (*sql.DB, *db.Migration) {
	conn, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "migrations.db"))
	require.NoError(t, err, "could not open sqlite database")
	t.Cleanup(func() { conn.Close() })

	migrations, err := db.Migrations()
	require.NoError(t, err, "could not load migrations")

	var target *db.Migration
	for _, migration := range migrations {
		if migration.ID == targetID {
			target = migration
			break
		}

		query, err := migration.SQL()
		require.NoError(t, err, "could not load migration %d", migration.ID)

		_, err = conn.Exec(query)
		require.NoError(t, err, "could not apply migration %d", migration.ID)
	}

	require.NotNil(t, target, "could not find migration %d", targetID)
	return conn, target
}

// Applies the migration to the database.
func applyMigration(t *testing.T, conn *sql.DB, migration *db.Migration) error {
	query, err := migration.SQL()
	require.NoError(t, err, "could not load SQL for migration %d", migration.ID)
	_, err = conn.Exec(query)
	return err
}

func TestUserEmailNocaseMigration(t *testing.T) {
	// Unnormalized emails are inserted directly into the users table before migrating.
	setup := func(t *testing.T) (*sql.DB, *db.Migration) {
		return migrateBefore(t, 11)
	}

	insertUser := func(t *testing.T, conn *sql.DB, n int, email string) {
		_, err := conn.Exec(
			"INSERT INTO users (id, email, password, role_id, created, modified) VALUES ($1, $2, $3, 1, datetime('now'), datetime('now'))",
			fmt.Sprintf("user%d", n), email, fmt.Sprintf("password%d", n),
		)
		require.NoError(t, err, "could not insert user fixture")
	}

	t.Run("Normalizes", func(t *testing.T) {
		conn, migration := setup(t)
		insertUser(t, conn, 1, "already.lower@example.com")
		insertUser(t, conn, 2, "Mixed.Case@Example.COM")
		insertUser(t, conn, 3, "  padded@example.com ")

		query, err := migration.SQL()
		require.NoError(t, err, "could not load SQL for user email nocase migration")
		_, err = conn.Exec(query)
		require.NoError(t, err, "could not apply user email nocase migration")

		expected := map[string]string{
			"user1": "already.lower@example.com",
			"user2": "mixed.case@example.com",
			"user3": "padded@example.com",
		}

		for id, email := range expected {
			var actual string
			require.NoError(t, conn.QueryRow("SELECT email FROM users WHERE id=$1", id).Scan(&actual), "could not fetch email for %s", id)
			require.Equal(t, email, actual, "email for %s was not normalized", id)
		}

		// The NOCASE unique index should prevent case-only duplicates
		_, err = conn.Exec(
			"INSERT INTO users (id, email, password, role_id, created, modified) VALUES ('user4', 'MIXED.case@example.com', 'password4', 1, datetime('now'), datetime('now'))",
		)
		require.ErrorContains(t, err, "UNIQUE constraint failed", "expected case-insensitive unique index on email")
	})

	t.Run("CaseDuplicates", func(t *testing.T) {
		conn, migration := setup(t)
		insertUser(t, conn, 1, "jane@example.com")
		insertUser(t, conn, 2, "Jane@Example.com")

		query, err := migration.SQL()
		require.NoError(t, err, "could not load SQL for user email nocase migration")
		_, err = conn.Exec(query)
		require.ErrorContains(t, err, "UNIQUE constraint failed", "expected migration to fail with case-only duplicate emails")
	})
}

func TestDaybreakSyncMigration(t *testing.T) {
	conn, migration := migrateBefore(t, 12)

	insertCounterparty := func(id, source, directory, directoryID string) {
		_, err := conn.Exec(
			"INSERT INTO counterparties (id, source, registered_directory, directory_id, protocol, common_name, endpoint, name, created, modified) VALUES ($1, $2, $3, $4, 'sunrise', $1, $1, $1, datetime('now'), datetime('now'))",
			id, source, directory, directoryID,
		)
		require.NoError(t, err, "could not insert counterparty fixture %s", id)
	}

	// Counterparties created by daybreak:import have the Daybreak UUID as the directory ID.
	insertCounterparty("cp1", "daybreak", "daybreak.rotational.io", "67E4A151-6607-505F-A6AC-55426AA8A677")
	insertCounterparty("cp2", "daybreak", "daybreak.rotational.io", "67e4a151-6607-505f-a6ac-55426aa8a677") // duplicate of cp1
	insertCounterparty("cp3", "daybreak", "daybreak.rotational.io", "0b7c2a9e-1d3f-4e5a-8b6c-7d8e9f0a1b2c")
	insertCounterparty("cp4", "gds", "trisatest.dev", "0B7C2A9E-1D3F-4E5A-8B6C-7D8E9F0A1B2C")
	insertCounterparty("cp5", "user", "daybreak.rotational.io", "0B7C2A9E-1D3F-4E5A-8B6C-7D8E9F0A1B2C")

	_, err := conn.Exec("INSERT INTO contacts (id, name, email, role, counterparty_id, created, modified) VALUES ('ct1', 'Jane', 'jane@example.com', 'Compliance', 'cp1', datetime('now'), datetime('now'))")
	require.NoError(t, err, "could not insert contact fixture")

	require.NoError(t, applyMigration(t, conn, migration), "could not apply daybreak sync migration")

	t.Run("DaybreakCounterparties", func(t *testing.T) {
		tests := []struct {
			id          string
			source      string
			directory   sql.NullString
			directoryID sql.NullString
		}{
			{"cp1", "daybreak", sql.NullString{String: "daybreaks.directory", Valid: true}, sql.NullString{String: "67e4a151-6607-505f-a6ac-55426aa8a677", Valid: true}},
			{"cp2", "user", sql.NullString{}, sql.NullString{}},
			{"cp3", "daybreak", sql.NullString{String: "daybreaks.directory", Valid: true}, sql.NullString{String: "0b7c2a9e-1d3f-4e5a-8b6c-7d8e9f0a1b2c", Valid: true}},
			{"cp4", "gds", sql.NullString{String: "trisatest.dev", Valid: true}, sql.NullString{String: "0B7C2A9E-1D3F-4E5A-8B6C-7D8E9F0A1B2C", Valid: true}},
			{"cp5", "user", sql.NullString{String: "daybreak.rotational.io", Valid: true}, sql.NullString{String: "0B7C2A9E-1D3F-4E5A-8B6C-7D8E9F0A1B2C", Valid: true}},
		}

		for _, tc := range tests {
			var (
				source                 string
				directory, directoryID sql.NullString
			)
			err := conn.QueryRow("SELECT source, registered_directory, directory_id FROM counterparties WHERE id=$1", tc.id).Scan(&source, &directory, &directoryID)
			require.NoError(t, err, "could not fetch counterparty %s", tc.id)
			require.Equal(t, tc.source, source, "expected only newer duplicates of a daybreak company to be converted to user records (%s)", tc.id)
			require.Equal(t, tc.directory, directory, "expected only daybreak counterparties to be moved to the daybreaks.directory registered directory (%s)", tc.id)
			require.Equal(t, tc.directoryID, directoryID, "expected only the directory ids of daybreak counterparties to be lowercased (%s)", tc.id)
		}
	})

	t.Run("UniqueDaybreakCompany", func(t *testing.T) {
		_, err := conn.Exec("UPDATE counterparties SET directory_id='67e4a151-6607-505f-a6ac-55426aa8a677' WHERE id='cp3'")
		require.ErrorContains(t, err, "UNIQUE constraint failed", "expected a daybreak company to be synced into only one counterparty")

		_, err = conn.Exec("UPDATE counterparties SET registered_directory='daybreaks.directory', directory_id='67e4a151-6607-505f-a6ac-55426aa8a677' WHERE id='cp5'")
		require.NoError(t, err, "expected the unique index to only apply to daybreak counterparties")
	})

	t.Run("ContactDefaults", func(t *testing.T) {
		var (
			primary    bool
			daybreakID sql.NullString
		)
		err := conn.QueryRow("SELECT is_primary, daybreak_id FROM contacts WHERE id='ct1'").Scan(&primary, &daybreakID)
		require.NoError(t, err, "could not fetch contact")
		require.False(t, primary, "expected existing contacts not to be primary")
		require.False(t, daybreakID.Valid, "expected contacts to be linked by the first sync, not the migration")
	})

	t.Run("UniqueContactDaybreakID", func(t *testing.T) {
		_, err := conn.Exec("INSERT INTO contacts (id, email, counterparty_id, daybreak_id, created, modified) VALUES ('ct2', 'a@example.com', 'cp1', 'aa', datetime('now'), datetime('now')), ('ct3', 'b@example.com', 'cp1', 'aa', datetime('now'), datetime('now'))")
		require.ErrorContains(t, err, "UNIQUE constraint failed", "expected the daybreak id of contacts to be unique")
	})

	t.Run("SingleSyncState", func(t *testing.T) {
		_, err := conn.Exec("INSERT INTO daybreak_sync (id, modified) VALUES (1, datetime('now'))")
		require.NoError(t, err, "expected the sync state row to be inserted")

		_, err = conn.Exec("INSERT INTO daybreak_sync (id, modified) VALUES (2, datetime('now'))")
		require.ErrorContains(t, err, "CHECK constraint failed", "expected the sync state to have only one row")
	})

	t.Run("Overrides", func(t *testing.T) {
		// Foreign keys are enabled per connection so use a single connection.
		ctx := context.Background()
		db, err := conn.Conn(ctx)
		require.NoError(t, err, "could not get a database connection")
		defer db.Close()

		_, err = db.ExecContext(ctx, "PRAGMA foreign_keys = on")
		require.NoError(t, err, "could not enable foreign keys")

		_, err = db.ExecContext(ctx, "INSERT INTO daybreak_overrides (daybreak_id, counterparty_id, reason, created, modified) VALUES ('67e4a151-6607-505f-a6ac-55426aa8a677', 'cp2', 'cloned', datetime('now'), datetime('now'))")
		require.NoError(t, err, "expected an override to be inserted")

		_, err = db.ExecContext(ctx, "INSERT INTO daybreak_overrides (daybreak_id, counterparty_id, reason, created, modified) VALUES ('67e4a151-6607-505f-a6ac-55426aa8a677', 'cp5', 'conflict', datetime('now'), datetime('now'))")
		require.ErrorContains(t, err, "UNIQUE constraint failed", "expected a daybreak company to be overridden only once")

		_, err = db.ExecContext(ctx, "INSERT INTO daybreak_overrides (daybreak_id, counterparty_id, reason, created, modified) VALUES ('0b7c2a9e-1d3f-4e5a-8b6c-7d8e9f0a1b2c', 'missing', 'conflict', datetime('now'), datetime('now'))")
		require.ErrorContains(t, err, "FOREIGN KEY constraint failed", "expected an override to reference a counterparty")

		_, err = db.ExecContext(ctx, "DELETE FROM counterparties WHERE id='cp2'")
		require.NoError(t, err, "could not delete the user record")

		var count int
		err = db.QueryRowContext(ctx, "SELECT count(*) FROM daybreak_overrides").Scan(&count)
		require.NoError(t, err, "could not count overrides")
		require.Zero(t, count, "expected deleting the user record to delete its override")
	})
}
