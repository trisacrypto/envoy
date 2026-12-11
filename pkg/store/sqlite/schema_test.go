package sqlite_test

import (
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

func TestUserEmailNocaseMigration(t *testing.T) {
	// Applies all migrations up to (but not including) the user email migration so
	// that unnormalized emails can be inserted directly into the users table.
	setup := func(t *testing.T) (*sql.DB, *db.Migration) {
		conn, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "migrations.db"))
		require.NoError(t, err, "could not open sqlite database")
		t.Cleanup(func() { conn.Close() })

		migrations, err := db.Migrations()
		require.NoError(t, err, "could not load migrations")

		var target *db.Migration
		for _, migration := range migrations {
			if migration.ID == 11 {
				target = migration
				break
			}

			query, err := migration.SQL()
			require.NoError(t, err, "could not load migration %d", migration.ID)

			_, err = conn.Exec(query)
			require.NoError(t, err, "could not apply migration %d", migration.ID)
		}

		require.NotNil(t, target, "could not find user email nocase migration")
		return conn, target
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
