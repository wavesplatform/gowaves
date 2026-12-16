package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCheckRevocationEntries(t *testing.T) {
	// The expected outcomes follow RevocationChecker.checkApprovedCRLs of Java PKIX.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test CA"},
		NotBefore:             time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2040, time.January, 1, 0, 0, 0, 0, time.UTC),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCRLSign | x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	issuer, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(42)}

	ts := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	before, after := ts.Add(-time.Hour), ts.Add(time.Hour)
	// The certificate issuer names the CRL issuer itself, so Java keeps the entry under the issuer of the certificate.
	certificateIssuerValue, err := asn1.Marshal([]asn1.RawValue{{Class: asn1.ClassContextSpecific, Tag: 4,
		IsCompound: true, Bytes: issuer.RawSubject}}) // GeneralNames with a single directoryName.
	require.NoError(t, err)
	certificateIssuer := pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 29}, Critical: true,
		Value: certificateIssuerValue}
	unknown := pkix.Extension{Id: asn1.ObjectIdentifier{1, 2, 3, 4}, Critical: true, Value: []byte{0x05, 0x00}}
	nonCritical := pkix.Extension{Id: asn1.ObjectIdentifier{1, 2, 3, 4}, Value: []byte{0x05, 0x00}}
	entry := func(serial int64, date time.Time, extensions ...pkix.Extension) x509.RevocationListEntry {
		return x509.RevocationListEntry{SerialNumber: big.NewInt(serial), RevocationTime: date,
			ExtraExtensions: extensions}
	}
	for _, test := range []struct {
		name    string
		entries []x509.RevocationListEntry
		err     string
	}{
		{"not listed", []x509.RevocationListEntry{entry(7, before)}, ""},
		{"revoked", []x509.RevocationListEntry{entry(42, before)}, "certificate 42 is revoked"},
		{"revoked later", []x509.RevocationListEntry{entry(42, after)}, ""},
		{"revoked with critical certificate issuer", []x509.RevocationListEntry{entry(42, before, certificateIssuer)},
			"certificate 42 is revoked"},
		{"unrecognized critical entry extension", []x509.RevocationListEntry{entry(42, after, unknown)},
			"unrecognized critical extension"},
		{"unrecognized non-critical entry extension", []x509.RevocationListEntry{entry(42, after, nonCritical)}, ""},
		{"unrecognized critical extension of another entry", []x509.RevocationListEntry{entry(7, before, unknown)},
			""},
		{"last of duplicate entries wins", []x509.RevocationListEntry{entry(42, before), entry(42, after)}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			crl, crlErr := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
				Number:                    big.NewInt(1),
				ThisUpdate:                time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
				NextUpdate:                time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC),
				RevokedCertificateEntries: test.entries,
			}, issuer, key)
			require.NoError(t, crlErr)
			rl, crlErr := parseRevocationList(crl)
			require.NoError(t, crlErr)
			checkErr := checkRevocation(cert, issuer, []*x509.RevocationList{rl}, ts)
			if test.err != "" {
				require.ErrorContains(t, checkErr, test.err)
				return
			}
			require.NoError(t, checkErr)
		})
	}
}

func TestCheckRevocationAcrossRevocationLists(t *testing.T) {
	// As in Java PKIX, a certificate is revoked if any current CRL of its issuer lists it, whatever the order.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test CA"},
		NotBefore:             time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2040, time.January, 1, 0, 0, 0, 0, time.UTC),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCRLSign | x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	issuer, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(42)}
	ts := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	revocationList := func(number int64, entries ...x509.RevocationListEntry) *x509.RevocationList {
		crl, crlErr := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
			Number:                    big.NewInt(number),
			ThisUpdate:                time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
			NextUpdate:                time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC),
			RevokedCertificateEntries: entries,
		}, issuer, key)
		require.NoError(t, crlErr)
		rl, crlErr := parseRevocationList(crl)
		require.NoError(t, crlErr)
		return rl
	}
	notListed := revocationList(1)
	listed := revocationList(2, x509.RevocationListEntry{SerialNumber: big.NewInt(42),
		RevocationTime: ts.Add(-time.Hour)})
	for _, test := range []struct {
		name         string
		revocations  []*x509.RevocationList
		expectRevoke bool
	}{
		{"not listed in either", []*x509.RevocationList{notListed, notListed}, false},
		{"listed in the second", []*x509.RevocationList{notListed, listed}, true},
		{"listed in the first", []*x509.RevocationList{listed, notListed}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkErr := checkRevocation(cert, issuer, test.revocations, ts)
			if test.expectRevoke {
				require.ErrorContains(t, checkErr, "certificate 42 is revoked")
				return
			}
			require.NoError(t, checkErr)
		})
	}
}
