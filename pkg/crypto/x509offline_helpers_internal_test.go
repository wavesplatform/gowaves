package crypto

import (
	"crypto"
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
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// Helpers that build certificates and CRLs for the tests of the offline certificate and CRL checks.

func testOIDECDSAWithSHA256() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
}
func testOIDECDSAWithSHA384() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 3}
}

type testIssuer struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
	der  []byte
}

func newTestKey(t testing.TB, curve elliptic.Curve) *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	require.NoError(t, err)
	return key
}

// testCATemplate returns a CA certificate template valid from 2026-01-01 to 2036-01-01.
func testCATemplate(serial int64, cn string) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"Test"}},
		NotBefore:             time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
}

// newTestCertificate creates a self-signed certificate from the template.
func newTestCertificate(t testing.TB, tmpl *x509.Certificate, key *ecdsa.PrivateKey) *testIssuer {
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &testIssuer{key: key, cert: cert, der: der}
}

// testDERName encodes a distinguished name in the given order of RDNs, each with one UTF8String attribute.
func testDERName(attributes ...string) []byte {
	oids := map[string]asn1.ObjectIdentifier{
		"CN": {2, 5, 4, 3}, "O": {2, 5, 4, 10}, "L": {2, 5, 4, 7}, "ST": {2, 5, 4, 8}, "C": {2, 5, 4, 6},
	}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for i := 0; i+1 < len(attributes); i += 2 {
			b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1ObjectIdentifier(oids[attributes[i]])
					b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) {
						b.AddBytes([]byte(attributes[i+1]))
					})
				})
			})
		}
	})
	return b.BytesOrPanic()
}

func addTestExtensions(b *cryptobyte.Builder, extensions []pkix.Extension) {
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for _, ext := range extensions {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1ObjectIdentifier(ext.Id)
				if ext.Critical {
					b.AddASN1Boolean(true)
				}
				b.AddASN1OctetString(ext.Value)
			})
		}
	})
}

func testExtension(id asn1.ObjectIdentifier, critical bool, value []byte) pkix.Extension {
	return pkix.Extension{Id: id, Critical: critical, Value: value}
}

// testCRLNumber returns a CRL number extension with the given value.
func testCRLNumber(n *big.Int) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1BigInt(n)
	return testExtension(oidExtensionCRLNumber(), false, b.BytesOrPanic())
}

// signTestTBS wraps an encoded TBS part into a signed certificate or CRL.
func signTestTBS(t testing.TB, tbs []byte, algorithm asn1.ObjectIdentifier, hash crypto.Hash,
	key *ecdsa.PrivateKey) []byte {
	h := hash.New()
	h.Write(tbs)
	signature, err := ecdsa.SignASN1(rand.Reader, key, h.Sum(nil))
	require.NoError(t, err)
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(tbs)
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) { b.AddASN1ObjectIdentifier(algorithm) })
		b.AddASN1BitString(signature)
	})
	return b.BytesOrPanic()
}

type testCRLEntry struct {
	serial     *big.Int
	rawSerial  []byte // The encoded serial number, instead of serial.
	revoked    time.Time
	rawRevoked []byte // The encoded revocation date, instead of revoked.
	extensions []pkix.Extension
}

// testCRL describes a CRL to build.
type testCRL struct {
	v1         bool
	issuer     []byte
	algorithm  asn1.ObjectIdentifier
	hash       crypto.Hash
	thisUpdate time.Time
	nextUpdate time.Time
	noNext     bool // Omit nextUpdate.
	// The encoded thisUpdate and nextUpdate, instead of thisUpdate and nextUpdate.
	rawThisUpdate, rawNextUpdate []byte
	entries                      []testCRLEntry
	extensions                   []pkix.Extension
	noExtField                   bool
}

func testCRLThisUpdate() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }
func testCRLNextUpdate() time.Time { return time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC) }

// defaultTestCRL returns a valid CRL of the issuer with CRL number 1, from 2026-12-01 to 2026-12-31.
func defaultTestCRL(issuer *testIssuer) testCRL {
	return testCRL{
		issuer:     issuer.cert.RawSubject,
		algorithm:  testOIDECDSAWithSHA256(),
		hash:       crypto.SHA256,
		thisUpdate: testCRLThisUpdate(),
		nextUpdate: testCRLNextUpdate(),
		extensions: []pkix.Extension{testCRLNumber(big.NewInt(1))},
	}
}

func (c testCRL) tbs() []byte {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		if !c.v1 {
			b.AddASN1Int64(1)
		}
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) { b.AddASN1ObjectIdentifier(c.algorithm) })
		b.AddBytes(c.issuer)
		addTestTime(b, c.thisUpdate, c.rawThisUpdate)
		if !c.noNext {
			addTestTime(b, c.nextUpdate, c.rawNextUpdate)
		}
		if len(c.entries) > 0 {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				for _, e := range c.entries {
					addTestCRLEntry(b, e)
				}
			})
		}
		if !c.noExtField && len(c.extensions) > 0 {
			b.AddASN1(cryptobyteasn1.Tag(0).Constructed().ContextSpecific(), func(b *cryptobyte.Builder) {
				addTestExtensions(b, c.extensions)
			})
		}
	})
	return b.BytesOrPanic()
}

// addTestCRLEntry adds one revoked certificate entry.
func addTestCRLEntry(b *cryptobyte.Builder, e testCRLEntry) {
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		if e.rawSerial != nil {
			b.AddBytes(e.rawSerial)
		} else {
			b.AddASN1BigInt(e.serial)
		}
		addTestTime(b, e.revoked, e.rawRevoked)
		if len(e.extensions) > 0 {
			addTestExtensions(b, e.extensions)
		}
	})
}

// addTestTime adds the encoded date if it is given, and the date as a GeneralizedTime otherwise.
func addTestTime(b *cryptobyte.Builder, t time.Time, encoded []byte) {
	if encoded != nil {
		b.AddBytes(encoded)
		return
	}
	b.AddASN1GeneralizedTime(t)
}

func (c testCRL) sign(t testing.TB, key *ecdsa.PrivateKey) []byte {
	return signTestTBS(t, c.tbs(), c.algorithm, c.hash, key)
}

// testTBSCertificate describes a certificate to build field by field. A version of 1 omits the version field.
type testTBSCertificate struct {
	version int
	issuer  []byte
	subject []byte
	key     *ecdsa.PrivateKey
	after   func(b *cryptobyte.Builder) // Fields after the subject public key info.
	// The encoded content of the validity, instead of 2026-01-01 to 2036-01-01.
	validity []byte
	// The encoded serial number, instead of 7.
	rawSerial []byte
}

func (c testTBSCertificate) sign(t testing.TB, signer *ecdsa.PrivateKey) []byte {
	spki, err := x509.MarshalPKIXPublicKey(c.key.Public())
	require.NoError(t, err)
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		if c.version > 1 {
			b.AddASN1(cryptobyteasn1.Tag(0).Constructed().ContextSpecific(), func(b *cryptobyte.Builder) {
				b.AddASN1Int64(int64(c.version - 1))
			})
		}
		if c.rawSerial != nil {
			b.AddBytes(c.rawSerial)
		} else {
			b.AddASN1Int64(7)
		}
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1ObjectIdentifier(testOIDECDSAWithSHA256())
		})
		b.AddBytes(c.issuer)
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			if c.validity != nil {
				b.AddBytes(c.validity)
				return
			}
			b.AddASN1GeneralizedTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			b.AddASN1GeneralizedTime(time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC))
		})
		b.AddBytes(c.subject)
		b.AddBytes(spki)
		if c.after != nil {
			c.after(b)
		}
	})
	return signTestTBS(t, b.BytesOrPanic(), testOIDECDSAWithSHA256(), crypto.SHA256, signer)
}

// testCertExtensions adds the extensions field of a v3 certificate.
func testCertExtensions(extensions ...pkix.Extension) func(b *cryptobyte.Builder) {
	return func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.Tag(3).Constructed().ContextSpecific(), func(b *cryptobyte.Builder) {
			addTestExtensions(b, extensions)
		})
	}
}
