package config_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/config"
	"go.rtnl.ai/confire"
)

// Daybreak license credentials for tests; the secret is 32 random bytes encoded as
// base64 without padding, the format shown on the Daybreak license credentials page.
const (
	testDaybreakClientID     = "01JFB2Y5Z8M3Q4R6S7T9V0W1XA"
	testDaybreakClientSecret = "EXKlPTX0N6jYr+yNX7IbACxKNuBFhDexo0YkK5NU+Z0"
)

// Returns n bytes encoded as base64 without padding to test the client secret length.
func encodedSecret(n int) string {
	return base64.RawStdEncoding.EncodeToString([]byte(strings.Repeat("s", n)))
}

func TestSunriseConfig(t *testing.T) {
	t.Run("InviteURL", func(t *testing.T) {
		tests := []struct {
			conf     config.SunriseConfig
			expected string
		}{
			{
				config.SunriseConfig{BaseURL: "https://example.com", InviteEndpoint: "/sunrise/review"},
				"https://example.com/sunrise/review",
			},
			{
				config.SunriseConfig{BaseURL: "http://localhost:8000", InviteEndpoint: "/sunrise/verify"},
				"http://localhost:8000/sunrise/verify",
			},
			{
				config.SunriseConfig{BaseURL: "https://example.com/", InviteEndpoint: "/sunrise/verify"},
				"https://example.com/sunrise/verify",
			},
			{
				// A base url that cannot be parsed results in a url with no host
				// rather than a panic.
				config.SunriseConfig{BaseURL: "http://[::1", InviteEndpoint: "/sunrise/verify"},
				"/sunrise/verify",
			},
		}

		for i, tc := range tests {
			require.Equal(t, tc.expected, tc.conf.InviteURL().String(), "test case %d failed", i)

			// The invite URL should not change on subsequent calls.
			require.Equal(t, tc.expected, tc.conf.InviteURL().String(), "test case %d changed on second call", i)
		}
	})

	// The caller adds the verification token to the invite URL, so each call must
	// return a new URL: one invitation's token must not appear in the next one.
	t.Run("NotShared", func(t *testing.T) {
		conf := config.SunriseConfig{BaseURL: "https://example.com", InviteEndpoint: "/sunrise/verify"}

		invite := conf.InviteURL()
		invite.RawQuery = "token=secret"

		require.NotSame(t, invite, conf.InviteURL(), "expected a new url on each call")
		require.Equal(t, "https://example.com/sunrise/verify", conf.InviteURL().String())
	})
}

func TestDaybreakConfig(t *testing.T) {
	// Returns a valid, enabled Daybreak config for the tests to modify.
	valid := func() config.DaybreakConfig {
		return config.DaybreakConfig{
			Enabled:      true,
			Endpoint:     "https://daybreaks.directory",
			ClientID:     testDaybreakClientID,
			ClientSecret: testDaybreakClientSecret,
			SyncInterval: 1 * time.Hour,
			SyncJitter:   1 * time.Minute,
			Timeout:      1 * time.Minute,
		}
	}

	t.Run("Disabled", func(t *testing.T) {
		// If Daybreak is disabled then nothing else is validated.
		tests := map[string]config.DaybreakConfig{
			"Empty": {},
			"OtherwiseInvalid": {
				Enabled:      false,
				Endpoint:     "http://[::1",
				SyncInterval: 1 * time.Second,
			},
		}

		for name, conf := range tests {
			require.NoError(t, conf.Validate(), "expected %s config to be valid", name)
		}
	})

	t.Run("Valid", func(t *testing.T) {
		conf := valid()
		require.NoError(t, conf.Validate(), "expected the config to be valid")

		// The sync interval and jitter must be greater than their limits.
		conf.SyncInterval = time.Minute + time.Second
		conf.SyncJitter = 2 * time.Second
		require.NoError(t, conf.Validate(), "expected the config to be valid above the sync limits")
	})

	t.Run("Invalid", func(t *testing.T) {
		tests := map[string]struct {
			mutate func(*config.DaybreakConfig)
			err    string
		}{
			"NoEndpoint": {
				func(c *config.DaybreakConfig) { c.Endpoint = "" },
				"invalid configuration: daybreak.endpoint is required but not set",
			},
			"BadEndpoint": {
				func(c *config.DaybreakConfig) { c.Endpoint = "http://[::1" },
				"invalid configuration: daybreak.endpoint not a valid url",
			},
			"EndpointNoScheme": {
				func(c *config.DaybreakConfig) { c.Endpoint = "daybreaks.directory" },
				"invalid configuration: daybreak.endpoint not a valid url",
			},
			"EndpointNoHost": {
				func(c *config.DaybreakConfig) { c.Endpoint = "https:///v1" },
				"invalid configuration: daybreak.endpoint not a valid url",
			},
			"NoClientID": {
				func(c *config.DaybreakConfig) { c.ClientID = "" },
				"invalid configuration: daybreak.client_id is required but not set",
			},
			"ClientIDNotULID": {
				func(c *config.DaybreakConfig) { c.ClientID = "1234567890" },
				"invalid configuration: daybreak.client_id must be a ulid",
			},
			"NoClientSecret": {
				func(c *config.DaybreakConfig) { c.ClientSecret = "" },
				"invalid configuration: daybreak.client_secret is required but not set",
			},
			"ClientSecretNotBase64": {
				func(c *config.DaybreakConfig) { c.ClientSecret = "not a base64 secret!" },
				"invalid configuration: daybreak.client_secret must be at least 32 bytes encoded as base64 without padding",
			},
			"ClientSecretPadded": {
				func(c *config.DaybreakConfig) { c.ClientSecret = testDaybreakClientSecret + "=" },
				"invalid configuration: daybreak.client_secret must be at least 32 bytes encoded as base64 without padding",
			},
			"ClientSecretTooShort": {
				func(c *config.DaybreakConfig) { c.ClientSecret = encodedSecret(31) },
				"invalid configuration: daybreak.client_secret must be at least 32 bytes encoded as base64 without padding",
			},
			"NoSyncInterval": {
				func(c *config.DaybreakConfig) { c.SyncInterval = 0 },
				"invalid configuration: daybreak.sync_interval sync interval must be greater than one minute",
			},
			"SyncIntervalAtLimit": {
				func(c *config.DaybreakConfig) { c.SyncInterval = time.Minute },
				"invalid configuration: daybreak.sync_interval sync interval must be greater than one minute",
			},
			"NoSyncJitter": {
				func(c *config.DaybreakConfig) { c.SyncJitter = 0 },
				"invalid configuration: daybreak.sync_jitter sync jitter must be greater than one second",
			},
			"SyncJitterAtLimit": {
				func(c *config.DaybreakConfig) { c.SyncJitter = time.Second },
				"invalid configuration: daybreak.sync_jitter sync jitter must be greater than one second",
			},
			"NoTimeout": {
				func(c *config.DaybreakConfig) { c.Timeout = 0 },
				"invalid configuration: daybreak.timeout timeout must be greater than zero",
			},
			"NegativeTimeout": {
				func(c *config.DaybreakConfig) { c.Timeout = -1 * time.Second },
				"invalid configuration: daybreak.timeout timeout must be greater than zero",
			},
		}

		for name, tc := range tests {
			conf := valid()
			tc.mutate(&conf)
			require.EqualError(t, conf.Validate(), tc.err, "expected %s config to be invalid", name)
		}
	})

	t.Run("Credentials", func(t *testing.T) {
		conf := valid()
		creds := conf.Credentials()
		require.Equal(t, testDaybreakClientID, creds.KeyID(nil), "expected the client id to be the hawk key id")

		key, err := creds.Key(testDaybreakClientID)
		require.NoError(t, err, "expected hawk to accept the secret of a valid config")

		expected, _ := base64.RawStdEncoding.DecodeString(testDaybreakClientSecret)
		require.Equal(t, expected, key, "expected hawk to sign with the decoded secret")

		// The config must accept exactly the secrets that hawk accepts; otherwise a valid
		// config could fail every request, or an invalid config could pass validation.
		for _, n := range []int{31, 32} {
			conf.ClientSecret = encodedSecret(n)
			_, herr := conf.Credentials().Key(testDaybreakClientID)
			require.Equal(t, herr == nil, conf.Validate() == nil, "expected config validation and hawk to agree on a %d byte secret", n)
		}
	})

	// Every problem with the config should be reported, not only the first one.
	t.Run("Multiple", func(t *testing.T) {
		conf := config.DaybreakConfig{Enabled: true}

		errs, ok := confire.ValidationErrors(conf.Validate())
		require.True(t, ok, "expected validation errors to be returned")
		require.Len(t, errs, 6)
		require.EqualError(t, errs[0], "invalid configuration: daybreak.endpoint is required but not set")
		require.EqualError(t, errs[1], "invalid configuration: daybreak.client_id is required but not set")
		require.EqualError(t, errs[2], "invalid configuration: daybreak.client_secret is required but not set")
		require.EqualError(t, errs[3], "invalid configuration: daybreak.sync_interval sync interval must be greater than one minute")
		require.EqualError(t, errs[4], "invalid configuration: daybreak.sync_jitter sync jitter must be greater than one second")
		require.EqualError(t, errs[5], "invalid configuration: daybreak.timeout timeout must be greater than zero")
	})
}
