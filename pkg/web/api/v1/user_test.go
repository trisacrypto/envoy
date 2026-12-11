package api_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/web/api/v1"
)

func TestUserPasswordStrength(t *testing.T) {
	t.Run("Invalid", func(t *testing.T) {
		testCases := []struct {
			password string
			err      string
		}{
			{"", "missing password: this field is required"},
			{"short", "invalid field password: password must be at least 8 characters"},
			{"   spacy   ", "invalid field password: password must not start or end with whitespace"},
			{"simplepassword", "invalid field password: password must contain uppercase letters, lowercase letters, numbers, and special characters"},
			{"simple3password", "invalid field password: password must contain uppercase letters, lowercase letters, numbers, and special characters"},
			{"SimplepassworD", "invalid field password: password must contain uppercase letters, lowercase letters, numbers, and special characters"},
			{"s!mplepassw?rd", "invalid field password: password must contain uppercase letters, lowercase letters, numbers, and special characters"},
		}

		for i, tc := range testCases {
			req := api.UserPassword{Password: tc.password}
			require.EqualError(t, req.Validate(), tc.err, "test case %d failed", i)
		}
	})

	t.Run("Valid", func(t *testing.T) {
		testCases := []string{
			"lowernum$symb0ls",
			"UpperNum31234122",
			"lowUP$sYUMbols",
			"UPPER0NLYNUM$MB0L",
		}

		for i, tc := range testCases {
			req := api.UserPassword{Password: tc}
			require.NoError(t, req.Validate(), "test case %d failed", i)
		}
	})
}

func TestUserValidate(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		testCases := []string{
			"jane@example.com",
			"Jane.Doe@Example.COM",
			"  jane@example.com  ",
			"jane+envoy@sub.example.co.uk",
		}

		for i, tc := range testCases {
			user := &api.User{Email: tc, Role: "admin"}
			require.NoError(t, user.Validate(), "test case %d failed", i)
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		testCases := []struct {
			user *api.User
			err  string
		}{
			{&api.User{Role: "admin"}, "missing email: this field is required"},
			{&api.User{Email: "   ", Role: "admin"}, "missing email: this field is required"},
			{&api.User{Email: "jane", Role: "admin"}, "invalid field email: must be a valid email address"},
			{&api.User{Email: "jane@", Role: "admin"}, "invalid field email: must be a valid email address"},
			{&api.User{Email: "@example.com", Role: "admin"}, "invalid field email: must be a valid email address"},
			{&api.User{Email: "jane@example.com, joe@example.com", Role: "admin"}, "invalid field email: must be a valid email address"},
			{&api.User{Email: "Jane Doe <jane@example.com>", Role: "admin"}, "invalid field email: must be a valid email address"},
			{&api.User{Email: "jane@example.com"}, "missing role: this field is required"},
		}

		for i, tc := range testCases {
			require.EqualError(t, tc.user.Validate(), tc.err, "test case %d failed", i)
		}
	})
}

func TestUserModelNormalizesEmail(t *testing.T) {
	testCases := []struct {
		email    string
		expected string
	}{
		{"jane@example.com", "jane@example.com"},
		{"Jane.Doe@Example.COM", "jane.doe@example.com"},
		{"  JANE@example.com\t", "jane@example.com"},
	}

	for i, tc := range testCases {
		user := &api.User{Email: tc.email, Role: "admin"}
		model, err := user.Model()
		require.NoError(t, err, "test case %d failed", i)
		require.Equal(t, tc.expected, model.Email, "test case %d failed", i)
	}
}

func TestNormalizeEmail(t *testing.T) {
	require.Equal(t, "jane@example.com", api.NormalizeEmail("  Jane@Example.com  "), "expected email to be trimmed and lowercased")
	require.Equal(t, "", api.NormalizeEmail("   "), "expected whitespace-only email to normalize to empty string")
}
