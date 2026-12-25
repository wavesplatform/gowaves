package crypto

import (
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// testTime encodes a UTCTime (kind 'U') or GeneralizedTime (kind 'G') element with the given content.
func testTime(kind byte, content string) []byte {
	tag := cryptobyteasn1.GeneralizedTime
	if kind == 'U' {
		tag = cryptobyteasn1.UTCTime
	}
	var b cryptobyte.Builder
	b.AddASN1(tag, func(b *cryptobyte.Builder) { b.AddBytes([]byte(content)) })
	return b.BytesOrPanic()
}

// The expected results are those of DerValue.getUTCTime and getGeneralizedTime on Temurin 21.0.13; the port
// was also compared with them on 360,000 random times, with no difference.
func TestParseJavaTime(t *testing.T) {
	const invalid = int64(-1)
	for _, tc := range []struct {
		kind    byte
		content string
		millis  int64
	}{
		{'U', "260101000000Z", 1767225600000},
		{'U', "2601010000Z", 1767225600000},         // Without seconds.
		{'U', "260231000000Z", 1772496000000},       // February 31 rolls over to March 3.
		{'U', "2602310000Z", 1772496000000},         // The same without seconds.
		{'U', "260431000000Z", 1777593600000},       // April 31 rolls over to May 1.
		{'U', "260101000000+0000", 1767225600000},   // Go rejects a zero offset.
		{'U', "260101000000-0000", 1767225600000},   // Go rejects a zero offset.
		{'U', "260101000000+2359", 1767139260000},   // The largest offset.
		{'U', "260101000000-2359", 1767311940000},   // The largest offset.
		{'U', "260101000000+2400", invalid},         // Go accepts an offset of 24 hours.
		{'U', "260101000000+0060", invalid},         // Minutes of the offset out of range.
		{'U', "2601010000+0100", invalid},           // Java reads the sign of the offset as the seconds.
		{'U', "500101000000Z", -631152000000},       // 1950.
		{'U', "491231235959Z", 2524607999000},       // 2049.
		{'U', "261301000000Z", invalid},             // Month 13.
		{'U', "260100000000Z", invalid},             // Day 0.
		{'U', "260132000000Z", invalid},             // Day 32.
		{'U', "260101240000Z", invalid},             // Hour 24.
		{'U', "260101006000Z", invalid},             // Minute 60.
		{'U', "260101000060Z", invalid},             // Second 60.
		{'U', "260101000000.5Z", invalid},           // No fraction in a UTCTime.
		{'U', "26010100000Z", invalid},              // One digit of seconds.
		{'U', "2601010000ZZ", invalid},              // An offset of two characters.
		{'U', "260101000000X", invalid},             // Garbage offset.
		{'U', "260101000000Z0000", invalid},         // Data after Z.
		{'U', "260101000000+", invalid},             // A sign without hours and minutes.
		{'U', " 60101000000Z", invalid},             // Not a digit.
		{'U', "260101000000+01000", invalid},        // Too long.
		{'G', "20260101000000Z", 1767225600000},     //
		{'G', "202601010000Z", 1767225600000},       // Go requires seconds.
		{'G', "20260101000000.5Z", 1767225600500},   //
		{'G', "20260101000000,5Z", 1767225600500},   // Go requires a dot.
		{'G', "20260101000000.120Z", 1767225600120}, // Go rejects a trailing zero.
		{'G', "20260101000000.123456789012Z", 1767225600123},
		{'G', "20261231235959.9999Z", 1798761599999}, // Truncated to milliseconds.
		{'G', "20260101000000.5+0100", 1767222000500},
		{'G', "20260101000000.5-0000", 1767225600500},
		{'G', "20260101000000+0100", 1767222000000},
		{'G', "20260230000000Z", 1772409600000},       // February 30 rolls over to March 2.
		{'G', "00000101000000Z", -62167219200000},     // Year 0.
		{'G', "00000101000000+2359", -62167305540000}, // Before year 0.
		{'G', "99991231235959-2359", 253402387139000}, // After year 9999.
		{'G', "20260101000000.Z", invalid},            // Empty fraction.
		{'G', "20260101000000.", invalid},             // Nothing after the separator.
		{'G', "20260101000000.1aZ", invalid},          // Not a digit in the fraction.
		{'G', "20260101000000.-0100", invalid},        // Empty fraction.
		{'G', "20260101000000.5", invalid},            // No offset.
		{'G', "202601010000+0100", invalid},           // Java reads the sign of the offset as the seconds.
		{'G', "2026010100000Z", invalid},              // One digit of seconds.
		{'G', "202601010000", invalid},                // Too short.
		{'G', "20260101000000.5Z0", invalid},          // Data after the offset.
	} {
		t.Run(string(tc.kind)+" "+tc.content, func(t *testing.T) {
			element := cryptobyte.String(testTime(tc.kind, tc.content))
			got, ok, err := readJavaTimeElement(&element)
			require.True(t, ok)
			if tc.millis == invalid {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.millis, got.t.UnixMilli())
		})
	}
}

func TestReadJavaTimeElementCanonical(t *testing.T) {
	for _, tc := range []struct {
		kind      byte
		content   string
		canonical bool
	}{
		{'U', "260101000000Z", true},
		{'G', "20260101000000Z", true},
		{'U', "2601010000Z", false},
		{'U', "260231000000Z", false},
		{'U', "260101000000+0100", false},
		{'G', "20260101000000.5Z", false},
		{'G', "202601010000Z", false},
	} {
		element := cryptobyte.String(testTime(tc.kind, tc.content))
		got, ok, err := readJavaTimeElement(&element)
		require.True(t, ok)
		require.NoError(t, err)
		assert.Equal(t, tc.canonical, got.canonical, tc.content)
	}
}

// javaTimesFixture is a root and a leaf issued by it, with the leaf's validity given as encoded dates.
type javaTimesFixture struct {
	root *testIssuer
}

func newJavaTimesFixture(t *testing.T) javaTimesFixture {
	return javaTimesFixture{root: newTestCertificate(t, testCATemplate(1, "Test Root"), newTestKey(t, elliptic.P256()))}
}

func (f javaTimesFixture) leaf(t *testing.T, validity ...[]byte) []byte {
	keyUsage := testExtension(oidExtensionKeyUsage(), true, []byte{0x03, 0x02, 0x07, 0x80}) // digitalSignature.
	return testTBSCertificate{version: 3, issuer: f.root.cert.RawSubject, subject: testDERName("CN", "Test Leaf"),
		key: newTestKey(t, elliptic.P256()), validity: slices.Concat(validity...),
		after: testCertExtensions(keyUsage)}.sign(t, f.root.key)
}

func TestJavaTimesInCertificate(t *testing.T) {
	f := newJavaTimesFixture(t)
	crl := defaultTestCRL(f.root).sign(t, f.root.key)
	start := testTime('U', "260101000000Z")
	march3 := time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		validity  [][]byte
		goParses  bool
		notBefore time.Time
		notAfter  time.Time // Zero if Java rejects the certificate.
	}{
		{"impossible date", [][]byte{start, testTime('U', "260231000000Z")}, false,
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), march3},
		{"zero offset", [][]byte{testTime('U', "260101000000+0000"), testTime('G', "20260303000000-0000")}, false,
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), march3},
		{"GeneralizedTime without seconds", [][]byte{start, testTime('G', "202603030000Z")}, false,
			time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), march3},
		{"fraction with a trailing zero", [][]byte{testTime('G', "20260101000000.120Z"),
			testTime('G', "20260303000000Z")}, false,
			time.Date(2026, 1, 1, 0, 0, 0, 120*int(time.Millisecond), time.UTC), march3},
		{"offset of 24 hours", [][]byte{start, testTime('U', "260303000000+2400")}, true, time.Time{}, time.Time{}},
		{"minutes with offset", [][]byte{start, testTime('U', "2603030000+0100")}, true, time.Time{}, time.Time{}},
		{"three dates", [][]byte{start, testTime('U', "260303000000Z"), start}, true, time.Time{}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			der := f.leaf(t, tc.validity...)
			_, goErr := x509.ParseCertificate(der)
			assert.Equal(t, tc.goParses, goErr == nil, "Go's parser")
			cert, err := ParseDERCertificate(der)
			chain := [][]byte{der, f.root.der}
			if tc.notAfter.IsZero() {
				assert.Error(t, err)
				_, err = ValidateCertificateChainOffline(chain, [][]byte{crl}, testChainTime().UnixMilli())
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, der, cert.Raw)
			assert.True(t, tc.notBefore.Equal(cert.NotBefore), cert.NotBefore)
			assert.True(t, tc.notAfter.Equal(cert.NotAfter), cert.NotAfter)
			// The signature covers the original encoding.
			require.NoError(t, f.root.cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate,
				cert.Signature))
			_, err = ValidateCertificateChainOffline([][]byte{der}, nil, testChainTime().UnixMilli())
			assert.NoError(t, err, "one certificate")
			crl := defaultTestCRL(f.root)
			crl.thisUpdate = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
			crlDER := crl.sign(t, f.root.key)
			_, err = ValidateCertificateChainOffline(chain, [][]byte{crlDER}, tc.notAfter.UnixMilli())
			assert.NoError(t, err, "at notAfter")
			_, err = ValidateCertificateChainOffline(chain, [][]byte{crlDER}, tc.notAfter.UnixMilli()+1)
			assert.Error(t, err, "after notAfter")
		})
	}
}

func TestJavaTimesInCRL(t *testing.T) {
	f := newJavaTimesFixture(t)
	leafDER := f.leaf(t)
	leaf, err := ParseDERCertificate(leafDER)
	require.NoError(t, err)
	ts := testChainTime().UnixMilli()
	for _, tc := range []struct {
		name       string
		change     func(c *testCRL)
		goParses   bool
		thisUpdate time.Time
		nextUpdate time.Time // Zero if Java rejects the CRL.
	}{
		{"zero offset and fraction", func(c *testCRL) {
			c.rawThisUpdate = testTime('U', "261201000000+0000")
			c.rawNextUpdate = testTime('G', "20261231000000.5Z")
		}, false, testCRLThisUpdate(), testCRLNextUpdate().Add(500 * time.Millisecond)},
		{"impossible date", func(c *testCRL) {
			c.rawThisUpdate = testTime('U', "261131000000Z")
		}, false, testCRLThisUpdate(), testCRLNextUpdate()},
		{"offset of 24 hours", func(c *testCRL) {
			c.rawNextUpdate = testTime('U', "261231000000+2400")
		}, true, time.Time{}, time.Time{}},
		{"revocation date with offset of 24 hours", func(c *testCRL) {
			c.entries = []testCRLEntry{{serial: big.NewInt(99), rawRevoked: testTime('U', "261201000000+2400")}}
		}, true, time.Time{}, time.Time{}},
		{"revocation date with zero offset", func(c *testCRL) {
			c.entries = []testCRLEntry{{serial: big.NewInt(99), rawRevoked: testTime('U', "261201000000-0000")}}
		}, false, testCRLThisUpdate(), testCRLNextUpdate()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := defaultTestCRL(f.root)
			tc.change(&c)
			der := c.sign(t, f.root.key)
			_, goErr := x509.ParseRevocationList(der)
			assert.Equal(t, tc.goParses, goErr == nil, "Go's parser")
			v, cErr := ValidateCRL(der, f.root.der, ts)
			_, chainErr := ValidateCertificateChainOffline([][]byte{leafDER, f.root.der}, [][]byte{der}, ts)
			if tc.nextUpdate.IsZero() {
				assert.Error(t, cErr)
				assert.Error(t, chainErr)
				return
			}
			require.NoError(t, cErr)
			assert.Equal(t, tc.thisUpdate.UnixMilli(), v.ThisUpdate)
			assert.Equal(t, tc.nextUpdate.UnixMilli(), v.NextUpdate)
			assert.NoError(t, chainErr)
			rl, pErr := parseDERRevocationList(der)
			require.NoError(t, pErr)
			assert.Equal(t, der, rl.Raw)
		})
	}
	t.Run("revocation date", func(t *testing.T) {
		c := defaultTestCRL(f.root)
		c.entries = []testCRLEntry{{serial: leaf.SerialNumber, rawRevoked: testTime('G', "202612100000Z")}}
		der := c.sign(t, f.root.key)
		rl, pErr := parseDERRevocationList(der)
		require.NoError(t, pErr)
		require.Len(t, rl.RevokedCertificateEntries, 1)
		revoked := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
		assert.True(t, revoked.Equal(rl.RevokedCertificateEntries[0].RevocationTime))
		chain := [][]byte{leafDER, f.root.der}
		_, vErr := ValidateCertificateChainOffline(chain, [][]byte{der}, revoked.UnixMilli()-1)
		assert.NoError(t, vErr, "before the revocation date")
		_, vErr = ValidateCertificateChainOffline(chain, [][]byte{der}, revoked.UnixMilli())
		assert.ErrorContains(t, vErr, "certificate is revoked")
	})
}

// TestParseCopyKeepsJavaRejections checks that a certificate or CRL that Go's parser reads only from a parse copy
// (here for a date with a zero offset or a critical subject key identifier) is still rejected for what Java
// rejects in it. Each control, the same input without the defect, parses only from a copy.
func TestParseCopyKeepsJavaRejections(t *testing.T) {
	f := newJavaTimesFixture(t)
	keyUsage := testExtension(oidExtensionKeyUsage(), true, []byte{0x03, 0x02, 0x07, 0x80}) // digitalSignature.
	subjectKeyID := testExtension(oidExtensionSubjectKeyID(), true, []byte{0x04, 0x02, 0x01, 0x02})
	zeroOffset := testTime('U', "260101000000+0000")
	march := testTime('U', "260303000000Z")
	start := testTime('U', "260101000000Z")
	certificate := func(validity []byte, extensions ...pkix.Extension) []byte {
		return testTBSCertificate{version: 3, issuer: f.root.cert.RawSubject, subject: testDERName("CN", "Test Leaf"),
			key: newTestKey(t, elliptic.P256()), validity: validity,
			after: testCertExtensions(extensions...)}.sign(t, f.root.key)
	}
	for _, tc := range []struct {
		name             string
		control, invalid []byte
		err              string
	}{
		{"zero offset and duplicate extension", certificate(slices.Concat(zeroOffset, march), keyUsage),
			certificate(slices.Concat(zeroOffset, march), keyUsage, keyUsage), "duplicate extension"},
		{"critical subject key identifier and duplicate extension",
			certificate(slices.Concat(start, march), keyUsage, subjectKeyID),
			certificate(slices.Concat(start, march), keyUsage, subjectKeyID, keyUsage), "duplicate extension"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, goErr := x509.ParseCertificate(tc.control)
			require.Error(t, goErr, "the control needs a parse copy")
			_, err := ParseDERCertificate(tc.control)
			require.NoError(t, err)
			_, err = ParseDERCertificate(tc.invalid)
			assert.ErrorContains(t, err, tc.err)
		})
	}

	ts := testChainTime().UnixMilli()
	withZeroOffset := func(change func(c *testCRL)) []byte {
		c := defaultTestCRL(f.root)
		c.rawThisUpdate = testTime('U', "261201000000+0000")
		change(&c)
		return c.sign(t, f.root.key)
	}
	control := withZeroOffset(func(*testCRL) {})
	_, goErr := x509.ParseRevocationList(control)
	require.Error(t, goErr, "the control needs a parse copy")
	_, err := ValidateCRL(control, f.root.der, ts)
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		crl  []byte
		err  string
	}{
		{"duplicate extension", withZeroOffset(func(c *testCRL) {
			c.extensions = append(c.extensions, testCRLNumber(big.NewInt(2)))
		}), "duplicate extensions not allowed"},
		{"duplicate entry extension", withZeroOffset(func(c *testCRL) {
			reason := testReasonCode(1)
			c.entries = []testCRLEntry{{serial: big.NewInt(99), revoked: testCRLThisUpdate(),
				extensions: []pkix.Extension{reason, reason}}}
		}), "CRL entry: duplicate extensions not allowed"},
		{"certificate issuer without directory name", withZeroOffset(func(c *testCRL) {
			issuer := testCertificateIssuer(func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.Tag(2).ContextSpecific(), func(b *cryptobyte.Builder) {
					b.AddBytes([]byte("ca.example.com"))
				})
			})
			c.entries = []testCRLEntry{{serial: big.NewInt(99), revoked: testCRLThisUpdate(),
				extensions: []pkix.Extension{issuer}}}
		}), "CertificateIssuer field does not contain an X.500 DN"},
		{"trailing byte", append(slices.Clone(control), 0), "expected one DER CRL"},
	} {
		t.Run("CRL "+tc.name, func(t *testing.T) {
			_, vErr := ValidateCRL(tc.crl, f.root.der, ts)
			assert.ErrorContains(t, vErr, tc.err)
		})
	}
}
