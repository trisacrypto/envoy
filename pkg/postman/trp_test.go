package postman

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/trisacrypto/envoy/pkg/store/models"
	"github.com/trisacrypto/trisa/pkg/openvasp/trp/v3"
	trisa "github.com/trisacrypto/trisa/pkg/trisa/api/v1beta1"
)

type stubPreparedTx struct {
	models.PreparedTransaction
	created bool
	lookup  func(field, value string) (*models.Counterparty, error)
}

func (s *stubPreparedTx) Created() bool {
	return s.created
}

func (s *stubPreparedTx) LookupCounterparty(field, value string) (*models.Counterparty, error) {
	if s.lookup != nil {
		return s.lookup(field, value)
	}
	return nil, errors.New("not found")
}

func TestTRPPacket_ResolveCounterparty_CallbackGuards(t *testing.T) {
	expected := &models.Counterparty{
		Name:       "Example VASP",
		CommonName: "vasp.example.com",
	}

	tests := []struct {
		name        string
		callback    string
		created     bool
		wantLookups []string
		wantErr     error
		wantFound   bool
	}{
		{
			name:        "Empty callback on created transaction returns ErrNoCounterpartyInfo",
			callback:    "",
			created:     true,
			wantLookups: nil,
			wantErr:     ErrNoCounterpartyInfo,
			wantFound:   false,
		},
		{
			name:        "Relative callback URL is skipped without lookup",
			callback:    "/transfers/123/resolve",
			created:     true,
			wantLookups: nil,
			wantErr:     ErrNoCounterpartyInfo,
			wantFound:   false,
		},
		{
			name:        "Non-HTTPS callback URL is skipped without lookup",
			callback:    "http://vasp.example.com/callback",
			created:     true,
			wantLookups: nil,
			wantErr:     ErrNoCounterpartyInfo,
			wantFound:   false,
		},
		{
			name:        "Invalid callback on existing transaction returns nil",
			callback:    "/relative/path",
			created:     false,
			wantLookups: nil,
			wantErr:     nil,
			wantFound:   false,
		},
		{
			name:        "Valid HTTPS callback resolves counterparty by hostname",
			callback:    "https://vasp.example.com:8443/callback",
			created:     true,
			wantLookups: []string{"vasp.example.com"},
			wantErr:     nil,
			wantFound:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var lookups []string
			db := &stubPreparedTx{
				created: tc.created,
				lookup: func(field, value string) (*models.Counterparty, error) {
					require.Equal(t, models.FieldCommonName, field, "expected counterparty lookup by common name")
					lookups = append(lookups, value)
					if value == expected.CommonName {
						return expected, nil
					}
					return nil, ErrCounterpartyNotFound
				},
			}

			packet := &TRPPacket{
				Packet:  Packet{DB: db},
				payload: &trisa.Payload{},
				message: &trp.Inquiry{Callback: tc.callback},
			}

			err := packet.ResolveCounterparty()
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr, "expected specific error for unresolvable counterparty")
			} else {
				require.NoError(t, err, "expected no error resolving counterparty")
			}

			require.Equal(t, tc.wantLookups, lookups, "unexpected counterparty hostname lookups")
			if tc.wantFound {
				require.Equal(t, expected, packet.Counterparty, "expected resolved counterparty to be attached to packet")
			} else {
				require.Nil(t, packet.Counterparty, "expected no counterparty to be attached to packet")
			}
		})
	}
}

func TestTRPPacket_ResolveCounterparty_MTLSDeduplication(t *testing.T) {
	expected := &models.Counterparty{
		Name:       "Alt VASP",
		CommonName: "alt.example.com",
	}

	var lookups []string
	db := &stubPreparedTx{
		created: true,
		lookup: func(field, value string) (*models.Counterparty, error) {
			require.Equal(t, models.FieldCommonName, field, "expected counterparty lookup by common name")
			lookups = append(lookups, value)
			if value == expected.CommonName {
				return expected, nil
			}
			return nil, ErrCounterpartyNotFound
		},
	}

	packet := &TRPPacket{
		Packet: Packet{DB: db},
		mtls: &tls.ConnectionState{
			PeerCertificates: []*x509.Certificate{
				{
					Subject:  pkix.Name{CommonName: "  "},
					DNSNames: []string{"", "alt.example.com", "alt.example.com"},
				},
			},
		},
	}

	err := packet.ResolveCounterparty()
	require.NoError(t, err, "expected mTLS peer certificate DNSName to resolve counterparty")
	require.Equal(t, []string{"alt.example.com"}, lookups, "expected empty hostnames to be skipped and duplicates deduplicated")
	require.Equal(t, expected, packet.Counterparty, "expected resolved counterparty to be attached to packet")
}
