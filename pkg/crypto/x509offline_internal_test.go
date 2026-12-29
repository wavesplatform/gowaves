package crypto

import (
	"crypto"
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

const hearthTestdata = "dcap/testdata/hearth"

func readHearthFixture(t testing.TB, name string) []byte {
	data, err := os.ReadFile(filepath.Join(hearthTestdata, name))
	require.NoError(t, err)
	return data
}

func TestParseDERCertificateSingleDER(t *testing.T) {
	ca := newTestCertificate(t, testCATemplate(1, "Test Root"), newTestKey(t, elliptic.P256()))
	other := newTestCertificate(t, testCATemplate(2, "Other Root"), newTestKey(t, elliptic.P256()))

	cert, err := ParseDERCertificate(ca.der)
	require.NoError(t, err)
	assert.Equal(t, ca.der, cert.Raw)

	for name, input := range map[string][]byte{
		"empty":           nil,
		"PEM":             pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.der}),
		"trailing zero":   append(append([]byte{}, ca.der...), 0),
		"two DER":         append(append([]byte{}, ca.der...), other.der...),
		"truncated":       ca.der[:len(ca.der)-1],
		"long length":     append([]byte{0x30, 0x83, 0x00}, ca.der[2:]...),
		"not certificate": {0x30, 0x00},
	} {
		t.Run(name, func(t *testing.T) {
			_, pErr := ParseDERCertificate(input)
			assert.Error(t, pErr)
		})
	}
}

func TestParseDERCertificateFixtures(t *testing.T) {
	for _, name := range []string{
		"intel-root.der", "signing.der", "test-root.der", "test-pck-ca.der", "pcs-test-root.der",
		"pcs-test-signer.der", "crl-without-number-issuer.der", "dstack-v3/root.der", "dstack-v3/tcb-signer.der",
		"devnet/root.der", "devnet/pck-issuer.der", "devnet/tcb-signer.der", "max-collateral/root.der",
		"max-collateral/signer.der", "startboost/root.der", "startboost/issuer.der", "startboost/signer.der",
		"crl-renewal/root.der", "crl-renewal/pck1.der", "pcs-replay/root.der", "pcs-replay/signer.der",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseDERCertificate(readHearthFixture(t, name))
			assert.NoError(t, err)
		})
	}
}

type certStructureCase struct {
	name string
	der  []byte
	ok   bool
}

// certStructureCases builds certificates that Go's parser accepts and Java's X509CertInfo may reject.
// The expected results were checked with JDK 21.
func certStructureCases(t testing.TB) []certStructureCase {
	signer := newTestKey(t, elliptic.P256())
	key := newTestKey(t, elliptic.P256())
	issuer := testDERName("CN", "Issuer")
	subject := testDERName("CN", "Subject")
	empty := []byte{0x30, 0x00}
	sanValue := func() []byte {
		var b cryptobyte.Builder
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.Tag(2).ContextSpecific(), func(b *cryptobyte.Builder) {
				b.AddBytes([]byte("example.com"))
			})
		})
		return b.BytesOrPanic()
	}()
	emptySAN := []byte{0x30, 0x00}
	basicConstraints := []byte{0x30, 0x00}
	// A name whose attribute has a second value, which Go ignores and Java rejects.
	var nb cryptobyte.Builder
	nb.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1ObjectIdentifier(asn1.ObjectIdentifier{2, 5, 4, 3})
				b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) { b.AddBytes([]byte("a")) })
				b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) { b.AddBytes([]byte("b")) })
			})
		})
	})
	extraValueName := nb.BytesOrPanic()
	uniqueID := func(tag uint8) func(b *cryptobyte.Builder) {
		return func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.Tag(tag).ContextSpecific(), func(b *cryptobyte.Builder) { b.AddBytes([]byte{0, 1}) })
		}
	}
	raw := func(field ...byte) func(b *cryptobyte.Builder) {
		return func(b *cryptobyte.Builder) { b.AddBytes(field) }
	}
	criticalSAN := testCertExtensions(testExtension(oidExtensionSubjectAltName(), true, sanValue))
	both := func(fs ...func(b *cryptobyte.Builder)) func(b *cryptobyte.Builder) {
		return func(b *cryptobyte.Builder) {
			for _, f := range fs {
				f(b)
			}
		}
	}
	var cases []certStructureCase
	for _, tc := range []struct {
		name string
		cert testTBSCertificate
		ok   bool
	}{
		{"v1", testTBSCertificate{version: 1, issuer: issuer, subject: subject, key: key}, true},
		{"v1 empty subject", testTBSCertificate{version: 1, issuer: issuer, subject: empty, key: key}, false},
		{"v1 with extensions", testTBSCertificate{version: 1, issuer: issuer, subject: subject, key: key,
			after: testCertExtensions(testExtension(oidExtensionBasicConstraints(), false, basicConstraints))}, false},
		{"v1 with unique id", testTBSCertificate{version: 1, issuer: issuer, subject: subject, key: key,
			after: uniqueID(1)}, false},
		{"v1 empty issuer", testTBSCertificate{version: 1, issuer: empty, subject: subject, key: key}, false},
		{"v2 with unique ids", testTBSCertificate{version: 2, issuer: issuer, subject: subject, key: key,
			after: both(uniqueID(1), uniqueID(2))}, true},
		{"v2 with extensions", testTBSCertificate{version: 2, issuer: issuer, subject: subject, key: key,
			after: testCertExtensions(testExtension(oidExtensionBasicConstraints(), false, basicConstraints))}, false},
		{"v2 empty subject", testTBSCertificate{version: 2, issuer: issuer, subject: empty, key: key}, true},
		{"v3 empty issuer", testTBSCertificate{version: 3, issuer: empty, subject: subject, key: key}, false},
		{"v3 extra attribute value in issuer", testTBSCertificate{version: 3, issuer: extraValueName,
			subject: subject, key: key}, false},
		{"v3 extra attribute value in subject", testTBSCertificate{version: 3, issuer: issuer,
			subject: extraValueName, key: key}, false},
		{"v3 empty subject without extensions", testTBSCertificate{version: 3, issuer: issuer, subject: empty,
			key: key}, true},
		{"v3 empty subject after unique id", testTBSCertificate{version: 3, issuer: issuer, subject: empty,
			key: key, after: uniqueID(1)}, true},
		{"v3 empty subject without SAN", testTBSCertificate{version: 3, issuer: issuer, subject: empty, key: key,
			after: testCertExtensions(testExtension(oidExtensionBasicConstraints(), false, basicConstraints))}, false},
		{"v3 empty subject with non-critical SAN", testTBSCertificate{version: 3, issuer: issuer, subject: empty,
			key: key, after: testCertExtensions(testExtension(oidExtensionSubjectAltName(), false, sanValue))}, false},
		{"v3 empty subject with empty SAN", testTBSCertificate{version: 3, issuer: issuer, subject: empty,
			key: key, after: testCertExtensions(testExtension(oidExtensionSubjectAltName(), true, emptySAN))}, false},
		{"v3 empty subject with critical SAN", testTBSCertificate{version: 3, issuer: issuer, subject: empty,
			key: key, after: testCertExtensions(testExtension(oidExtensionSubjectAltName(), true, sanValue))}, true},
		{"v3 with extensions", testTBSCertificate{version: 3, issuer: issuer, subject: subject, key: key,
			after: testCertExtensions(testExtension(oidExtensionBasicConstraints(), false, basicConstraints))}, true},
		// Unique identifiers as Java's X509CertInfo and UniqueIdentity read them: either form, BER allowed, a BIT
		// STRING with at most 7 unused bits and enough bits. Go's parser skips only the primitive form in DER.
		{"v2 constructed unique id", testTBSCertificate{version: 2, issuer: issuer, subject: subject, key: key,
			after: raw(0xa1, 0x01, 0x00)}, true},
		{"v2 constructed unique id with indefinite length", testTBSCertificate{version: 2, issuer: issuer,
			subject: subject, key: key, after: raw(0xa2, 0x80, 0x00, 0x00)}, false},
		{"v3 empty subject after constructed unique id", testTBSCertificate{version: 3, issuer: issuer,
			subject: empty, key: key, after: both(raw(0xa1, 0x01, 0x00), criticalSAN)}, true},
		{"v3 empty subject after constructed subject unique id", testTBSCertificate{version: 3, issuer: issuer,
			subject: empty, key: key, after: both(uniqueID(1), raw(0xa2, 0x01, 0x00), criticalSAN)}, true},
		{"v3 empty subject after unique id with non-minimal length", testTBSCertificate{version: 3,
			issuer: issuer, subject: empty, key: key, after: both(raw(0x81, 0x81, 0x01, 0x00), criticalSAN)}, true},
		{"v3 unique id with 7 unused bits", testTBSCertificate{version: 3, issuer: issuer, subject: subject,
			key: key, after: raw(0x81, 0x02, 0x07, 0xff)}, true},
		{"v3 unique id with 8 unused bits", testTBSCertificate{version: 3, issuer: issuer, subject: subject,
			key: key, after: raw(0x81, 0x02, 0x08, 0x00)}, false},
		{"v3 unique id with negative unused bits", testTBSCertificate{version: 3, issuer: issuer, subject: subject,
			key: key, after: raw(0x81, 0x02, 0x80, 0x00)}, false},
		{"v3 unique id with unused bits and no bits", testTBSCertificate{version: 3, issuer: issuer,
			subject: subject, key: key, after: raw(0x81, 0x01, 0x01)}, false},
		{"v3 empty unique id", testTBSCertificate{version: 3, issuer: issuer, subject: subject, key: key,
			after: raw(0x82, 0x00)}, false},
		{"v3 constructed unique id with 8 unused bits", testTBSCertificate{version: 3, issuer: issuer,
			subject: subject, key: key, after: raw(0xa1, 0x01, 0x08)}, false},
		{"v3 truncated element after key", testTBSCertificate{version: 3, issuer: issuer, subject: subject,
			key: key, after: raw(0x04, 0x05, 0x00)}, false},
		{"v3 unique id then truncated element", testTBSCertificate{version: 3, issuer: issuer, subject: subject,
			key: key, after: both(uniqueID(1), raw(0x04, 0x05, 0x00))}, false},
		{"v3 element with high tag number after key", testTBSCertificate{version: 3, issuer: issuer,
			subject: subject, key: key, after: raw(0x9f, 0x01, 0x00)}, false},
		{"v3 other element after key", testTBSCertificate{version: 3, issuer: issuer, subject: subject, key: key,
			after: raw(0x04, 0x00)}, true},
	} {
		cases = append(cases, certStructureCase{name: tc.name, der: tc.cert.sign(t, signer), ok: tc.ok})
	}
	return cases
}

func TestParseDERCertificateJavaStructure(t *testing.T) {
	for _, tc := range certStructureCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseDERCertificate(tc.der)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func oidExtensionBasicConstraints() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, 19} }

type crlTestCase struct {
	name   string
	crl    []byte
	issuer []byte
	ts     int64
	err    string // Expected error text; empty if the CRL is valid.
	want   CRLValidity
}

func millis(t time.Time) int64 { return t.UnixMilli() }

// crlTestCases builds the CRL validation cases from generated certificates and CRLs.
func crlTestCases(t testing.TB) []crlTestCase {
	root := newTestCertificate(t, testCATemplate(1, "Test Root"), newTestKey(t, elliptic.P256()))
	other := newTestCertificate(t, testCATemplate(2, "Other Root"), newTestKey(t, elliptic.P256()))
	noCRLSignTmpl := testCATemplate(3, "No CRL Sign")
	noCRLSignTmpl.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature
	noCRLSign := newTestCertificate(t, noCRLSignTmpl, newTestKey(t, elliptic.P256()))
	noKUTmpl := testCATemplate(4, "No Key Usage")
	noKUTmpl.KeyUsage, noKUTmpl.IsCA = 0, false
	noKU := newTestCertificate(t, noKUTmpl, newTestKey(t, elliptic.P256()))
	p384 := newTestCertificate(t, testCATemplate(5, "P-384 Root"), newTestKey(t, elliptic.P384()))
	// A key usage extension without any bit set: Go reads it as KeyUsage 0, like an absent extension.
	emptyKUKey := newTestKey(t, elliptic.P256())
	emptyKUName := testDERName("CN", "Empty Key Usage")
	emptyKUDER := testTBSCertificate{version: 3, issuer: emptyKUName, subject: emptyKUName, key: emptyKUKey,
		after: testCertExtensions(testExtension(oidExtensionKeyUsage(), true, []byte{0x03, 0x01, 0x00}))}.
		sign(t, emptyKUKey)
	emptyKUCert, err := x509.ParseCertificate(emptyKUDER)
	require.NoError(t, err)
	emptyKU := &testIssuer{key: emptyKUKey, cert: emptyKUCert, der: emptyKUDER}
	yearOne := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)

	inWindow := millis(testCRLThisUpdate().Add(time.Hour))
	valid := func(n int64) CRLValidity {
		return CRLValidity{Number: big.NewInt(n), NextUpdate: millis(testCRLNextUpdate()),
			ThisUpdate: millis(testCRLThisUpdate())}
	}
	with := func(issuer *testIssuer, f func(c *testCRL)) []byte {
		c := defaultTestCRL(issuer)
		f(&c)
		return c.sign(t, issuer.key)
	}
	number := func(n *big.Int) func(c *testCRL) {
		return func(c *testCRL) { c.extensions = []pkix.Extension{testCRLNumber(n)} }
	}
	addExt := func(ext pkix.Extension) func(c *testCRL) {
		return func(c *testCRL) { c.extensions = append(c.extensions, ext) }
	}
	maxNumber := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 160), big.NewInt(1))
	crl := with(root, func(*testCRL) {})
	badSignature := append([]byte{}, crl...)
	badSignature[len(badSignature)-1] ^= 1
	numberWithTrailingData := testCRLNumber(big.NewInt(1))
	numberWithTrailingData.Value = append(numberWithTrailingData.Value, 0)
	unknownOID := asn1.ObjectIdentifier{1, 2, 3, 4}
	ski := asn1.ObjectIdentifier{2, 5, 29, 14}
	aki := asn1.ObjectIdentifier{2, 5, 29, 35}
	akiValue := []byte{0x30, 0x03, 0x80, 0x01, 0x01}

	return []crlTestCase{
		{name: "valid", crl: crl, issuer: root.der, ts: inWindow, want: valid(1)},
		{name: "at thisUpdate", crl: crl, issuer: root.der, ts: millis(testCRLThisUpdate()), want: valid(1)},
		{name: "before thisUpdate", crl: crl, issuer: root.der, ts: millis(testCRLThisUpdate()) - 1,
			err: "CRL is outside its validity window"},
		{name: "at nextUpdate", crl: crl, issuer: root.der, ts: millis(testCRLNextUpdate()), want: valid(1)},
		{name: "after nextUpdate", crl: crl, issuer: root.der, ts: millis(testCRLNextUpdate()) + 1,
			err: "CRL is outside its validity window"},
		{name: "trailing byte", crl: append(append([]byte{}, crl...), 0), issuer: root.der, ts: inWindow,
			err: "expected one DER CRL"},
		{name: "PEM", crl: pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crl}), issuer: root.der,
			ts: inWindow, err: "failed to parse CRL"},
		{name: "issuer certificate with trailing byte", crl: crl, issuer: append(append([]byte{}, root.der...), 0),
			ts: inWindow, err: "expected one DER certificate"},
		{name: "wrong issuer", crl: crl, issuer: other.der, ts: inWindow,
			err: "CRL issuer does not match the certificate"},
		{name: "issuer name in other case and spacing", crl: with(root, func(c *testCRL) {
			c.issuer = testDERName("O", "test", "CN", "  test   ROOT ")
		}), issuer: root.der, ts: inWindow, want: valid(1)},
		{name: "issuer name in other order", crl: with(root, func(c *testCRL) {
			c.issuer = testDERName("CN", "Test Root", "O", "Test")
		}), issuer: root.der, ts: inWindow, err: "CRL issuer does not match the certificate"},
		{name: "key usage without CRL signing", crl: with(noCRLSign, func(*testCRL) {}), issuer: noCRLSign.der,
			ts: inWindow, err: "certificate does not allow CRL signing"},
		{name: "key usage without bits", crl: with(emptyKU, func(*testCRL) {}), issuer: emptyKU.der,
			ts: inWindow, err: "certificate does not allow CRL signing"},
		// Go's parser gives a zero time for both an absent nextUpdate and one at 0001-01-01T00:00:00Z.
		{name: "nextUpdate in year 1", crl: with(root, func(c *testCRL) {
			c.thisUpdate, c.nextUpdate = yearOne, yearOne
		}), issuer: root.der, ts: millis(yearOne), want: CRLValidity{Number: big.NewInt(1),
			NextUpdate: millis(yearOne), ThisUpdate: millis(yearOne)}},
		{name: "no key usage, not a CA", crl: with(noKU, func(*testCRL) {}), issuer: noKU.der, ts: inWindow,
			want: valid(1)},
		{name: "delta CRL indicator", crl: with(root, addExt(testExtension(oidExtensionDeltaCRLIndicator(), true,
			[]byte{0x02, 0x01, 0x01}))), issuer: root.der, ts: inWindow, err: "expected a full, unscoped CRL"},
		{name: "issuing distribution point", crl: with(root, addExt(testExtension(
			oidExtensionIssuingDistributionPoint(), true, []byte{0x30, 0x00}))), issuer: root.der, ts: inWindow,
			err: "expected a full, unscoped CRL"},
		{name: "unknown critical extension", crl: with(root, addExt(testExtension(unknownOID, true,
			[]byte{0x05, 0x00}))), issuer: root.der, ts: inWindow, err: "expected a full, unscoped CRL"},
		{name: "unknown non-critical extension", crl: with(root, addExt(testExtension(unknownOID, false,
			[]byte{0x05, 0x00}))), issuer: root.der, ts: inWindow, want: valid(1)},
		{name: "known critical extension", crl: with(root, addExt(testExtension(ski, true,
			[]byte{0x04, 0x01, 0x01}))), issuer: root.der, ts: inWindow, want: valid(1)},
		{name: "authority key identifier", crl: with(root, addExt(testExtension(aki, false, akiValue))),
			issuer: root.der, ts: inWindow, want: valid(1)},
		// Java's CRLExtensions builds every extension of a type in its OIDMap, critical or not, and rejects the
		// CRL if that fails.
		{name: "non-critical inhibit anyPolicy", crl: with(root, addExt(testExtension(
			oidExtensionInhibitAnyPolicy(), false, []byte{0x02, 0x01, 0x00}))), issuer: root.der, ts: inWindow,
			err: "invalid extension 2.5.29.54"},
		{name: "critical inhibit anyPolicy", crl: with(root, addExt(testExtension(
			oidExtensionInhibitAnyPolicy(), true, []byte{0x02, 0x01, 0x00}))), issuer: root.der, ts: inWindow,
			want: valid(1)},
		{name: "non-critical basic constraints that does not parse", crl: with(root, addExt(testExtension(
			oidExtensionBasicConstraints(), false, []byte{0x04, 0x00}))), issuer: root.der, ts: inWindow,
			err: "invalid extension 2.5.29.19"},
		{name: "non-critical policy mappings that do not parse", crl: with(root, addExt(testExtension(
			oidExtensionPolicyMappings(), false, []byte{0x05, 0x00}))), issuer: root.der, ts: inWindow,
			err: "invalid extension 2.5.29.33"},
		// Go's parser does not check these values in a CRL, and Java reads them with BER allowed.
		{name: "basic constraints with cA 0x01 and a long-form length", crl: with(root, addExt(testExtension(
			oidExtensionBasicConstraints(), false, []byte{0x30, 0x81, 0x03, 0x01, 0x01, 0x01}))), issuer: root.der,
			ts: inWindow, want: valid(1)},
		{name: "critical inhibit anyPolicy with a redundant zero", crl: with(root, addExt(testExtension(
			oidExtensionInhibitAnyPolicy(), true, []byte{0x02, 0x02, 0x00, 0x01}))), issuer: root.der,
			ts: inWindow, want: valid(1)},
		{name: "policy mappings with indefinite lengths", crl: with(root, addExt(testExtension(
			oidExtensionPolicyMappings(), false, []byte{0x30, 0x80, 0x30, 0x80, 0x06, 0x02, 0x2a, 0x03, 0x06, 0x02,
				0x2a, 0x04, 0x00, 0x00, 0x00, 0x00}))), issuer: root.der, ts: inWindow, want: valid(1)},
		{name: "authority key identifier with unknown field", crl: with(root, addExt(testExtension(aki, false,
			[]byte{0x30, 0x03, 0x83, 0x01, 0x01}))), issuer: root.der, ts: inWindow,
			err: "invalid extension 2.5.29.35"},
		{name: "entry with non-critical inhibit anyPolicy", crl: with(root, func(c *testCRL) {
			c.entries = []testCRLEntry{{serial: big.NewInt(9), revoked: testCRLThisUpdate(),
				extensions: []pkix.Extension{testExtension(oidExtensionInhibitAnyPolicy(), false,
					[]byte{0x02, 0x01, 0x00})}}}
		}), issuer: root.der, ts: inWindow, err: "CRL entry: invalid extension 2.5.29.54"},
		{name: "duplicate CRL number", crl: with(root, addExt(testCRLNumber(big.NewInt(2)))), issuer: root.der,
			ts: inWindow, err: "duplicate extensions"},
		{name: "duplicate entry extension", crl: with(root, func(c *testCRL) {
			reason := testExtension(asn1.ObjectIdentifier{2, 5, 29, 21}, false, []byte{0x0a, 0x01, 0x01})
			c.entries = []testCRLEntry{{serial: big.NewInt(9), revoked: testCRLThisUpdate(),
				extensions: []pkix.Extension{reason, reason}}}
		}), issuer: root.der, ts: inWindow, err: "duplicate extensions"},
		{name: "entry with unknown critical extension", crl: with(root, func(c *testCRL) {
			c.entries = []testCRLEntry{{serial: big.NewInt(9), revoked: testCRLThisUpdate(),
				extensions: []pkix.Extension{testExtension(unknownOID, true, []byte{0x05, 0x00})}}}
		}), issuer: root.der, ts: inWindow, want: valid(1)},
		{name: "ECDSA with SHA-384", crl: with(root, func(c *testCRL) {
			c.algorithm, c.hash = testOIDECDSAWithSHA384(), crypto.SHA384
		}), issuer: root.der, ts: inWindow, err: "expected an ECDSA-SHA256 CRL signature"},
		{name: "P-384 issuer", crl: with(p384, func(*testCRL) {}), issuer: p384.der, ts: inWindow,
			err: "expected a P-256 issuer key"},
		{name: "no nextUpdate", crl: with(root, func(c *testCRL) { c.noNext = true }),
			issuer: root.der, ts: inWindow, err: "CRL has no nextUpdate"},
		{name: "no CRL number", crl: with(root, func(c *testCRL) { c.extensions = nil }), issuer: root.der,
			ts: inWindow, err: "CRL has no CRL Number"},
		{name: "CRL number zero", crl: with(root, number(big.NewInt(0))), issuer: root.der, ts: inWindow,
			want: valid(0)},
		{name: "negative CRL number", crl: with(root, number(big.NewInt(-1))), issuer: root.der, ts: inWindow,
			err: "invalid CRL Number"},
		{name: "CRL number of 160 bits", crl: with(root, number(maxNumber)), issuer: root.der, ts: inWindow,
			want: CRLValidity{Number: maxNumber, NextUpdate: millis(testCRLNextUpdate()),
				ThisUpdate: millis(testCRLThisUpdate())}},
		{name: "CRL number of 161 bits", crl: with(root, number(new(big.Int).Lsh(big.NewInt(1), 160))),
			issuer: root.der, ts: inWindow, err: "invalid CRL Number"},
		{name: "CRL number with trailing data", crl: with(root, func(c *testCRL) {
			c.extensions = []pkix.Extension{numberWithTrailingData}
		}), issuer: root.der, ts: inWindow, err: "malformed CRL Number"},
		{name: "bad signature", crl: badSignature, issuer: root.der, ts: inWindow, err: "CRL validation failed"},
		{name: "signed by other key", crl: defaultTestCRL(root).sign(t, other.key), issuer: root.der,
			ts: inWindow, err: "CRL validation failed"},
		{name: "v1 with CRL number", crl: with(root, func(c *testCRL) { c.v1 = true }), issuer: root.der,
			ts: inWindow, want: valid(1)},
		{name: "v1 without extensions", crl: with(root, func(c *testCRL) { c.v1, c.extensions = true, nil }),
			issuer: root.der, ts: inWindow, err: "CRL has no CRL Number"},
		{name: "empty issuer", crl: with(root, func(c *testCRL) { c.issuer = []byte{0x30, 0x00} }),
			issuer: root.der, ts: inWindow, err: "failed to parse CRL"},
		// Go's parser ignores a second value of an attribute, Java's X500Name rejects it.
		{name: "extra attribute value in issuer", crl: with(root, func(c *testCRL) {
			var b cryptobyte.Builder
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
					b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
						b.AddASN1ObjectIdentifier(asn1.ObjectIdentifier{2, 5, 4, 3})
						b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) { b.AddBytes([]byte("Test Root")) })
						b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) { b.AddBytes([]byte("b")) })
					})
				})
			})
			c.issuer = b.BytesOrPanic()
		}), issuer: root.der, ts: inWindow, err: "failed to parse CRL: invalid issuer name"},
	}
}

func TestValidateCRLGenerated(t *testing.T) {
	for _, tc := range crlTestCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateCRL(tc.crl, tc.issuer, tc.ts)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 0, tc.want.Number.Cmp(got.Number), "number %s, want %s", got.Number, tc.want.Number)
			assert.Equal(t, tc.want.NextUpdate, got.NextUpdate)
			assert.Equal(t, tc.want.ThisUpdate, got.ThisUpdate)
		})
	}
}

// TestValidateCRLFixtures checks the PR fixtures. The expected values were obtained from a copy of Scala's
// P256Curve.validateCrl run on JDK 21.
func TestValidateCRLFixtures(t *testing.T) {
	ts := func(s string) int64 {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return v.UnixMilli()
	}
	nov25, dec11 := ts("2026-11-25T00:00:00Z"), ts("2026-12-11T00:00:00Z")
	for _, tc := range []struct {
		crl, issuer string
		ts          int64
		err         string
		number      int64
		next, this  int64
	}{
		{crl: "crl-without-number.der", issuer: "crl-without-number-issuer.der", ts: nov25,
			err: "CRL has no CRL Number"},
		{crl: "crl-without-number.der", issuer: "test-root.der", ts: nov25,
			err: "CRL issuer does not match the certificate"},
		{crl: "test-root-crl.der", issuer: "test-pck-ca.der", ts: nov25,
			err: "CRL issuer does not match the certificate"},
		{crl: "test-root-crl.der", issuer: "test-root.der", ts: nov25,
			number: 1, next: 1893456000000, this: 1795392000000},
		{crl: "test-root-crl-revoked.der", issuer: "test-root.der", ts: nov25,
			number: 2, next: 1893456000000, this: 1795392000000},
		{crl: "test-root-crl.der", issuer: "test-root.der", ts: 1795392000000 - 1,
			err: "CRL is outside its validity window"},
		{crl: "test-root-crl.der", issuer: "test-root.der", ts: 1893456000000,
			number: 1, next: 1893456000000, this: 1795392000000},
		{crl: "test-root-crl.der", issuer: "test-root.der", ts: 1893456000000 + 1,
			err: "CRL is outside its validity window"},
		{crl: "crl-renewal/renewed.der", issuer: "crl-renewal/root.der", ts: nov25,
			number: 3, next: 1893456000000, this: 1795392000000},
		{crl: "crl-renewal/signer-revoked.der", issuer: "crl-renewal/root.der", ts: nov25,
			number: 2, next: 1893456000000, this: 1795305600000},
		{crl: "crl-renewal/pck1-crl.der", issuer: "crl-renewal/pck1.der", ts: nov25,
			number: 1, next: 1893456000000, this: 1795219200000},
		{crl: "crl-renewal/pck2-crl.der", issuer: "crl-renewal/pck2.der", ts: nov25,
			number: 1, next: 1893456000000, this: 1795219200000},
		// Both PCK CAs have the same name, so only the signature tells them apart.
		{crl: "crl-renewal/pck1-crl.der", issuer: "crl-renewal/pck2.der", ts: nov25,
			err: "CRL validation failed"},
		{crl: "devnet/pck-crl.der", issuer: "devnet/pck-issuer.der", ts: dec11,
			number: 1, next: 2111616000000, this: 1796083200000},
		{crl: "dstack-v3/root-crl.der", issuer: "dstack-v3/root.der", ts: dec11,
			number: 1, next: 1803647040000, this: 1772111040000},
		{crl: "dstack-v3/root-crl.der", issuer: "intel-root.der", ts: dec11,
			number: 1, next: 1803647040000, this: 1772111040000},
		{crl: "max-collateral/root-crl.der", issuer: "max-collateral/root.der", ts: nov25,
			number: 1, next: 1827047212000, this: 1795511212000},
		{crl: "pcs-test-root-crl.der", issuer: "pcs-test-root.der", ts: nov25,
			number: 1, next: 1893456000000, this: 1795392000000},
		{crl: "startboost/pck-crl.der", issuer: "startboost/issuer.der", ts: nov25,
			number: 1, next: 1893456000000, this: 1795392000000},
	} {
		t.Run(tc.crl+" "+tc.issuer, func(t *testing.T) {
			got, err := ValidateCRL(readHearthFixture(t, tc.crl), readHearthFixture(t, tc.issuer), tc.ts)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, big.NewInt(tc.number), got.Number)
			assert.Equal(t, tc.next, got.NextUpdate)
			assert.Equal(t, tc.this, got.ThisUpdate)
		})
	}
}

// TestBERInSignedPartKnownLimit pins a known limit of parity, "BER inside the signed part" in the plan of the
// Ride V10 DCAP functions: Java reads every field of the signed part with BER allowed, Go's parser requires DER.
// Gowaves rejects each BER input below, which Scala accepts (measured on Temurin 21.0.13 with BouncyCastle
// 1.85.2); the DER control of each is accepted by both. A change in either result needs the plan updated.
func TestBERInSignedPartKnownLimit(t *testing.T) {
	f := newJavaTimesFixture(t)
	ts := testChainTime().UnixMilli()
	crlNumber := func(value []byte) func(c *testCRL) {
		return func(c *testCRL) {
			c.extensions = []pkix.Extension{testExtension(oidExtensionCRLNumber(), false, value)}
		}
	}
	entry := func(e testCRLEntry) func(c *testCRL) {
		return func(c *testCRL) {
			e.revoked = testCRLThisUpdate()
			c.entries = []testCRLEntry{e}
		}
	}
	authorityKeyID := func(value []byte) func(c *testCRL) {
		return func(c *testCRL) {
			c.extensions = append(c.extensions, testExtension(oidExtensionAuthorityKeyID(), false, value))
		}
	}
	reasonCode := func(value []byte) []pkix.Extension {
		return []pkix.Extension{testExtension(asn1.ObjectIdentifier{2, 5, 29, 21}, false, value)}
	}
	for _, tc := range []struct {
		name        string
		der, ber    func(c *testCRL)
		scalaNumber int64 // The CRL number Scala returns for the BER input.
	}{
		{"CRL number with a long-form length", crlNumber([]byte{0x02, 0x01, 0x05}),
			crlNumber([]byte{0x02, 0x81, 0x01, 0x05}), 5},
		{"entry serial with a leading zero", entry(testCRLEntry{rawSerial: []byte{0x02, 0x01, 0x07}}),
			entry(testCRLEntry{rawSerial: []byte{0x02, 0x02, 0x00, 0x07}}), 1},
		{"reason code with a long-form length",
			entry(testCRLEntry{serial: big.NewInt(99), extensions: reasonCode([]byte{0x0a, 0x01, 0x01})}),
			entry(testCRLEntry{serial: big.NewInt(99), extensions: reasonCode([]byte{0x0a, 0x81, 0x01, 0x01})}), 1},
		{"authority key identifier with a long-form length",
			authorityKeyID([]byte{0x30, 0x04, 0x80, 0x02, 0x01, 0x02}),
			authorityKeyID([]byte{0x30, 0x81, 0x04, 0x80, 0x02, 0x01, 0x02}), 1},
	} {
		t.Run("CRL "+tc.name, func(t *testing.T) {
			build := func(change func(c *testCRL)) []byte {
				c := defaultTestCRL(f.root)
				change(&c)
				return c.sign(t, f.root.key)
			}
			v, err := ValidateCRL(build(tc.der), f.root.der, ts)
			require.NoError(t, err)
			assert.Equal(t, tc.scalaNumber, v.Number.Int64())
			_, err = ValidateCRL(build(tc.ber), f.root.der, ts)
			assert.Error(t, err, "Scala returns CRL number %d", tc.scalaNumber)
		})
	}
	t.Run("certificate serial with a leading zero", func(t *testing.T) {
		certificate := func(serial []byte) []byte {
			return testTBSCertificate{version: 3, issuer: f.root.cert.RawSubject, subject: testDERName("CN", "Test Leaf"),
				key: newTestKey(t, elliptic.P256()), rawSerial: serial}.sign(t, f.root.key)
		}
		_, err := ParseDERCertificate(certificate([]byte{0x02, 0x01, 0x01}))
		require.NoError(t, err)
		_, err = ParseDERCertificate(certificate([]byte{0x02, 0x02, 0x00, 0x01}))
		assert.Error(t, err, "Java parses the certificate")
	})
}
