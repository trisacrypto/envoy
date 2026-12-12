package config

import (
	"encoding/base64"
	"net/url"
	"time"

	"go.rtnl.ai/confire"
	"go.rtnl.ai/ulid"
	"go.rtnl.ai/x/hawk"
)

type SunriseConfig struct {
	Enabled        bool   `default:"true" desc:"if false, it will not be possible to send sunrise emails and sunrise endpoints will return a 404"`
	BaseURL        string `split_words:"true" env:"TRISA_WEB_ORIGIN" default:"http://localhost:8000" desc:"the base url for handling sunrise requests, to put into outgoing emails"`
	InviteEndpoint string `split_words:"true" default:"/sunrise/verify" desc:"the path of the endpoint for sunrise token verification"`
	RequireOTP     bool   `split_words:"true" default:"true" desc:"if true, the sunrise verification process will require an OTP to be entered by the user even on successful verification token validation"`
}

// The minimum length of the decoded Daybreak client secret in bytes. Hawk rejects
// shorter secrets because the secret is used directly as an HMAC-SHA256 key.
const daybreakMinSecretLength = 32

type DaybreakConfig struct {
	Enabled      bool          `default:"false" desc:"if true, the Daybreak counterparties will sync and be available in the web UI"`
	Endpoint     string        `default:"https://daybreaks.directory" desc:"the endpoint of the Daybreak service"`
	ClientID     string        `split_words:"true" desc:"the client id of your license key (a ULID), required if enabled"`
	ClientSecret string        `split_words:"true" desc:"the client secret of your license key (base64 encoded without padding), required if enabled"`
	SyncInterval time.Duration `split_words:"true" default:"1h" desc:"the interval at which to sync the Daybreak counterparties"`
	SyncJitter   time.Duration `split_words:"true" default:"1m" desc:"the window around the interval to randomize interval timing"`
	Timeout      time.Duration `default:"1m" desc:"the timeout for each request to the Daybreak API, increase if downloading the full dataset times out"`
}

func (c *SunriseConfig) InviteURL() *url.URL {
	invite, _ := url.Parse(c.BaseURL)
	if invite == nil {
		invite = &url.URL{}
	}

	invite.Path = c.InviteEndpoint
	return invite
}

func (c *DaybreakConfig) Validate() (err error) {
	if !c.Enabled {
		return nil
	}

	if c.Endpoint == "" {
		err = confire.Join(err, confire.Required("daybreak", "endpoint"))
	} else if uri, perr := url.Parse(c.Endpoint); perr != nil || uri.Scheme == "" || uri.Host == "" {
		err = confire.Join(err, confire.Invalid("daybreak", "endpoint", "not a valid url"))
	}

	if c.ClientID == "" {
		err = confire.Join(err, confire.Required("daybreak", "client_id"))
	} else if _, perr := ulid.Parse(c.ClientID); perr != nil {
		err = confire.Join(err, confire.Invalid("daybreak", "client_id", "must be a ulid"))
	}

	if c.ClientSecret == "" {
		err = confire.Join(err, confire.Required("daybreak", "client_secret"))
	} else if secret, derr := base64.RawStdEncoding.DecodeString(c.ClientSecret); derr != nil || len(secret) < daybreakMinSecretLength {
		err = confire.Join(err, confire.Invalid("daybreak", "client_secret", "must be at least 32 bytes encoded as base64 without padding"))
	}

	if c.SyncInterval <= time.Minute {
		err = confire.Join(err, confire.Invalid("daybreak", "sync_interval", "sync interval must be greater than one minute"))
	}

	if c.SyncJitter <= time.Second {
		err = confire.Join(err, confire.Invalid("daybreak", "sync_jitter", "sync jitter must be greater than one second"))
	}

	if c.Timeout <= 0 {
		err = confire.Join(err, confire.Invalid("daybreak", "timeout", "timeout must be greater than zero"))
	}

	return err
}

// Credentials returns the Hawk credentials used to sign requests to Daybreak with the
// license key. The config should be validated before the credentials are used.
func (c *DaybreakConfig) Credentials() *hawk.Credential {
	return &hawk.Credential{
		ClientID: c.ClientID,
		Secret:   c.ClientSecret,
	}
}
