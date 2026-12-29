package dcap_test

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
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

	"github.com/wavesplatform/gowaves/pkg/crypto/dcap"
)

func TestIssuerRoleFixtures(t *testing.T) {
	for _, tc := range []struct {
		path string
		role string // Empty for an error; every such fixture is a root CA.
	}{
		{"devnet/pck-issuer.der", dcap.RolePCKPlatform},
		{"startboost/issuer.der", dcap.RolePCKPlatform},
		{"test-pck-ca.der", dcap.RolePCKPlatform},
		{"devnet/tcb-signer.der", dcap.RoleTCBSigning},
		{"signing.der", dcap.RoleTCBSigning},
		{"dstack-v3/tcb-signer.der", dcap.RoleTCBSigning},
		{"pcs-test-signer.der", dcap.RoleTCBSigning},
		{"startboost/signer.der", dcap.RoleTCBSigning},
		{"max-collateral/signer.der", dcap.RoleTCBSigning},
		{"intel-root.der", ""},
		{"devnet/root.der", ""},
		{"test-root.der", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			der, err := os.ReadFile(filepath.Join("testdata", "hearth", tc.path))
			require.NoError(t, err)
			role, err := dcap.IssuerRole(der)
			if tc.role == "" {
				assert.ErrorContains(t, err, errUnsupportedProfile)
				assert.Empty(t, role)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.role, role)
		})
	}
}

func TestIssuerRoleEncoding(t *testing.T) {
	der, err := os.ReadFile(filepath.Join("testdata", "hearth", "devnet", "pck-issuer.der"))
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	for _, tc := range []struct {
		name  string
		input []byte
	}{
		{"empty", nil},
		{"PEM", pemBytes},
		{"trailing byte", append(append([]byte{}, der...), 0)},
		{"two certificates", append(append([]byte{}, der...), der...)},
		{"truncated", der[:len(der)-1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, rErr := dcap.IssuerRole(tc.input)
			assert.Error(t, rErr)
		})
	}
}

// issuerCase describes a generated certificate: its subject, key, basic constraints and key usage.
type issuerCase struct {
	name    string
	subject []byte
	issuer  []byte        // The Intel SGX Root CA name if nil.
	key     crypto.Signer // The subject key; P-256 if nil.
	// ca, pathLen and noPathLen set basic constraints as Go's template does; rawBC replaces the extension.
	ca         bool
	noBC       bool
	pathLen    int
	noPathLen  bool
	rawBC      []byte
	rawBCSoft  bool // rawBC is not critical.
	rawKU      []byte
	usage      x509.KeyUsage
	noKeyUsage bool
	extra      []pkix.Extension // Added after the other extensions.
	expected   string           // Empty for an error.
	// err is the expected error of a case without a role; errUnsupportedProfile if empty.
	err string
	// java is the role JDK 21 gives where Go's certificate parser rejects the certificate and Java does not.
	// Such cases are known limits of parity, listed in the plan of the Ride V10 DCAP functions.
	java string
	// javaRejects marks a case where Java's certificate parser fails and Gowaves returns expected; also a known
	// limit of parity.
	javaRejects bool
}

func testRDN(oid asn1.ObjectIdentifier, tag cryptobyteasn1.Tag, value string) func(b *cryptobyte.Builder) {
	return func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1ObjectIdentifier(oid)
				b.AddASN1(tag, func(b *cryptobyte.Builder) { b.AddBytes([]byte(value)) })
			})
		})
	}
}

type testAttr struct {
	keyword, value string
}

// attrOID returns the object identifier of a name attribute by its RFC 2253 keyword.
func attrOID(keyword string) asn1.ObjectIdentifier {
	switch keyword {
	case "CN":
		return asn1.ObjectIdentifier{2, 5, 4, 3}
	case "O":
		return asn1.ObjectIdentifier{2, 5, 4, 10}
	case "OU":
		return asn1.ObjectIdentifier{2, 5, 4, 11}
	case "L":
		return asn1.ObjectIdentifier{2, 5, 4, 7}
	case "ST":
		return asn1.ObjectIdentifier{2, 5, 4, 8}
	case "C":
		return asn1.ObjectIdentifier{2, 5, 4, 6}
	default:
		panic("unknown attribute " + keyword)
	}
}

func testName(t testing.TB, tag cryptobyteasn1.Tag, attrs ...testAttr) []byte {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for _, a := range attrs {
			testRDN(attrOID(a.keyword), tag, a.value)(b)
		}
	})
	der, err := b.Bytes()
	require.NoError(t, err)
	return der
}

const (
	tagPrintable = cryptobyteasn1.Tag(19)
	tagUTF8      = cryptobyteasn1.Tag(12)
	tagIA5       = cryptobyteasn1.Tag(22)
	tagNumeric   = cryptobyteasn1.Tag(18)
)

// intelName builds CN=<cn>,O=Intel Corporation,L=Santa Clara,ST=CA,C=US in DER order (CN first).
func intelName(t testing.TB, tag cryptobyteasn1.Tag, cn string) []byte {
	return testName(t, tag, testAttr{"CN", cn}, testAttr{"O", "Intel Corporation"},
		testAttr{"L", "Santa Clara"}, testAttr{"ST", "CA"}, testAttr{"C", "US"})
}

func testRawBasicConstraints(t testing.TB, ca bool, pathLen *int64) []byte {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1Boolean(ca)
		if pathLen != nil {
			b.AddASN1Int64(*pathLen)
		}
	})
	der, err := b.Bytes()
	require.NoError(t, err)
	return der
}

func (c issuerCase) build(t testing.TB, signer *ecdsa.PrivateKey) []byte {
	key := c.key
	if key == nil {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		key = k
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		RawSubject:   c.subject,
		RawIssuer:    c.issuer,
		NotBefore:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     c.usage,
	}
	if tmpl.RawIssuer == nil {
		tmpl.RawIssuer = intelName(t, tagUTF8, "Intel SGX Root CA")
	}
	if c.noKeyUsage {
		tmpl.KeyUsage = 0
	}
	if c.rawKU != nil {
		tmpl.ExtraExtensions = append(tmpl.ExtraExtensions,
			pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 15}, Value: c.rawKU})
	}
	tmpl.ExtraExtensions = append(tmpl.ExtraExtensions, c.extra...)
	switch {
	case c.rawBC != nil:
		tmpl.ExtraExtensions = append(tmpl.ExtraExtensions,
			pkix.Extension{Id: asn1.ObjectIdentifier{2, 5, 29, 19}, Critical: !c.rawBCSoft, Value: c.rawBC})
	case !c.noBC:
		tmpl.BasicConstraintsValid = true
		tmpl.IsCA = c.ca
		if c.ca && !c.noPathLen {
			tmpl.MaxPathLen = c.pathLen
			tmpl.MaxPathLenZero = c.pathLen == 0
		}
	}
	parent := &x509.Certificate{RawSubject: tmpl.RawIssuer}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, key.Public(), signer)
	require.NoError(t, err)
	return der
}

const (
	pckUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	tcbUsage = x509.KeyUsageDigitalSignature
)

func generatedIssuerCases(t testing.TB) []issuerCase {
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	platform := intelName(t, tagPrintable, "Intel SGX PCK Platform CA")
	processor := intelName(t, tagPrintable, "Intel SGX PCK Processor CA")
	tcb := intelName(t, tagPrintable, "Intel SGX TCB Signing")
	minusOne, one, tooLong := int64(-1), int64(1), int64(1)<<40
	return []issuerCase{
		{name: "PCK platform", subject: platform, ca: true, usage: pckUsage, expected: dcap.RolePCKPlatform},
		{name: "PCK processor", subject: processor, ca: true, usage: pckUsage, expected: dcap.RolePCKProcessor},
		{name: "PCK platform UTF8String", subject: intelName(t, tagUTF8, "Intel SGX PCK Platform CA"), ca: true,
			usage: pckUsage, expected: dcap.RolePCKPlatform},
		{name: "PCK platform other letter case and spaces",
			subject: intelName(t, tagUTF8, "intel  SGX pck PLATFORM ca"), ca: true, usage: pckUsage,
			expected: dcap.RolePCKPlatform},
		{name: "PCK platform with extra usage bits", subject: platform, ca: true,
			usage: pckUsage | x509.KeyUsageDigitalSignature | x509.KeyUsageKeyAgreement, expected: dcap.RolePCKPlatform},
		{name: "PCK platform path length 1", subject: platform, ca: true, pathLen: 1, usage: pckUsage},
		{name: "PCK platform without path length", subject: platform, ca: true, noPathLen: true, usage: pckUsage},
		{name: "PCK platform not a CA", subject: platform, usage: pckUsage},
		{name: "PCK platform without basic constraints", subject: platform, noBC: true, usage: pckUsage},
		{name: "PCK platform without CRL signing", subject: platform, ca: true, usage: x509.KeyUsageCertSign},
		{name: "PCK platform without certificate signing", subject: platform, ca: true, usage: x509.KeyUsageCRLSign},
		{name: "PCK platform without key usage", subject: platform, ca: true, noKeyUsage: true},
		{name: "PCK platform P-384 key", subject: platform, key: p384, ca: true, usage: pckUsage, err: errNotP256},
		{name: "PCK platform Ed25519 key", subject: platform, key: ed, ca: true, usage: pckUsage, err: errNotP256},
		{name: "PCK name in reverse order", subject: testName(t, tagPrintable, testAttr{"C", "US"},
			testAttr{"ST", "CA"}, testAttr{"L", "Santa Clara"}, testAttr{"O", "Intel Corporation"},
			testAttr{"CN", "Intel SGX PCK Platform CA"}), ca: true, usage: pckUsage},
		{name: "PCK name with extra attribute", subject: testName(t, tagPrintable,
			testAttr{"CN", "Intel SGX PCK Platform CA"}, testAttr{"OU", "SGX"}, testAttr{"O", "Intel Corporation"},
			testAttr{"L", "Santa Clara"}, testAttr{"ST", "CA"}, testAttr{"C", "US"}), ca: true, usage: pckUsage},
		{name: "PCK name other common name", subject: intelName(t, tagPrintable, "Intel SGX PCK Platform CA2"),
			ca: true, usage: pckUsage},
		{name: "PCK name with TCB profile", subject: platform, usage: tcbUsage},
		{name: "TCB signer", subject: tcb, usage: tcbUsage, expected: dcap.RoleTCBSigning},
		{name: "TCB signer UTF8String", subject: intelName(t, tagUTF8, "Intel SGX TCB Signing"), usage: tcbUsage,
			expected: dcap.RoleTCBSigning},
		{name: "TCB signer with non-repudiation", subject: tcb,
			usage: tcbUsage | x509.KeyUsageContentCommitment, expected: dcap.RoleTCBSigning},
		{name: "TCB signer without basic constraints", subject: tcb, noBC: true, usage: tcbUsage,
			expected: dcap.RoleTCBSigning},
		{name: "TCB signer CA with negative path length", subject: tcb,
			rawBC: testRawBasicConstraints(t, true, &minusOne), usage: tcbUsage, java: dcap.RoleTCBSigning},
		{name: "TCB signer with malformed non-critical basic constraints", subject: tcb,
			rawBC: []byte{0x05, 0x00}, rawBCSoft: true, usage: tcbUsage, java: dcap.RoleTCBSigning},
		{name: "TCB signer with critical malformed basic constraints", subject: tcb,
			rawBC: []byte{0x05, 0x00}, usage: tcbUsage, err: errParse},
		{name: "TCB signer with path length beyond int", subject: tcb,
			rawBC: testRawBasicConstraints(t, true, &tooLong), usage: tcbUsage, err: errParse},
		{name: "TCB signer with non-critical path length beyond int", subject: tcb,
			rawBC: testRawBasicConstraints(t, true, &tooLong), rawBCSoft: true, usage: tcbUsage,
			expected: dcap.RoleTCBSigning},
		{name: "PCK platform with non-critical path length beyond int", subject: platform,
			rawBC: testRawBasicConstraints(t, true, &tooLong), rawBCSoft: true, usage: pckUsage},
		{name: "TCB signer with critical truncated basic constraints", subject: tcb,
			rawBC: []byte{0x30, 0x01, 0x30}, usage: tcbUsage, err: errParse},
		{name: "TCB signer with non-critical truncated basic constraints", subject: tcb,
			rawBC: []byte{0x30, 0x01, 0x30}, rawBCSoft: true, usage: tcbUsage, expected: dcap.RoleTCBSigning},
		{name: "PCK platform with malformed non-critical key usage", subject: platform, ca: true,
			rawKU: []byte{0x05, 0x00}, err: errParse},
		{name: "TCB signer not a CA with path length", subject: tcb,
			rawBC: testRawBasicConstraints(t, false, &one), usage: tcbUsage, expected: dcap.RoleTCBSigning},
		{name: "TCB signer CA", subject: tcb, ca: true, usage: tcbUsage},
		{name: "TCB signer CA without path length", subject: tcb, ca: true, noPathLen: true, usage: tcbUsage},
		{name: "TCB signer with certificate signing", subject: tcb, usage: tcbUsage | x509.KeyUsageCertSign},
		{name: "TCB signer with CRL signing", subject: tcb, usage: tcbUsage | x509.KeyUsageCRLSign},
		{name: "TCB signer without digital signature", subject: tcb, usage: x509.KeyUsageContentCommitment},
		{name: "TCB signer without key usage", subject: tcb, noKeyUsage: true},
		{name: "TCB signer P-384 key", subject: tcb, key: p384, usage: tcbUsage, err: errNotP256},
		{name: "TCB name with PCK profile", subject: tcb, ca: true, usage: pckUsage},
		// Go's name parser rejects these issuer names; Java accepts them (checked on Temurin 21.0.13).
		{name: "TCB signer with PrintableString @ in issuer", subject: tcb,
			issuer: testName(t, tagPrintable, testAttr{"CN", "user@example"}), usage: tcbUsage,
			expected: dcap.RoleTCBSigning},
		{name: "TCB signer with non-ASCII IA5String in issuer", subject: tcb,
			issuer: testName(t, tagIA5, testAttr{"CN", "caf\xe9"}), usage: tcbUsage, expected: dcap.RoleTCBSigning},
		{name: "TCB signer with letter in NumericString in issuer", subject: tcb,
			issuer: testName(t, tagNumeric, testAttr{"CN", "12a"}), usage: tcbUsage, expected: dcap.RoleTCBSigning},
		{name: "TCB signer with invalid UTF8String in issuer", subject: tcb,
			issuer: testName(t, tagUTF8, testAttr{"CN", "\xff"}), usage: tcbUsage, expected: dcap.RoleTCBSigning},
		// Java builds every extension of a type it knows and rejects the certificate if a critical one does not
		// parse; Go ignores extension types it does not read (checked on Temurin 21.0.13).
		{name: "TCB signer with critical malformed private key usage period", subject: tcb, usage: tcbUsage,
			extra:    []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 16}, Critical: true, Value: []byte{0x04, 0x00}}},
			expected: dcap.RoleTCBSigning, javaRejects: true},
		// Java keeps a non-critical extension that does not parse apart, without a duplicate check; Go rejects
		// any repeated extension (checked on Temurin 21.0.13).
		{name: "TCB signer with duplicate malformed issuer alternative names", subject: tcb, usage: tcbUsage,
			extra: []pkix.Extension{
				{Id: asn1.ObjectIdentifier{2, 5, 29, 18}, Value: []byte{0x04, 0x00}},
				{Id: asn1.ObjectIdentifier{2, 5, 29, 18}, Value: []byte{0x04, 0x00}},
			}, java: dcap.RoleTCBSigning},
		{name: "TCB name with other organization", subject: testName(t, tagPrintable,
			testAttr{"CN", "Intel SGX TCB Signing"}, testAttr{"O", "Intel Corp"}, testAttr{"L", "Santa Clara"},
			testAttr{"ST", "CA"}, testAttr{"C", "US"}), usage: tcbUsage},
	}
}

// The errors of IssuerRole: a certificate that does not parse, a key that is not on P-256, and any other
// certificate without a role.
const (
	errParse              = "DCAP certificate profile validation failed: failed to parse certificates"
	errNotP256            = "expected a P-256 issuer key"
	errUnsupportedProfile = "unsupported DCAP issuer certificate profile"
)

func TestIssuerRoleGenerated(t *testing.T) {
	signer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	for _, tc := range generatedIssuerCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			role, rErr := dcap.IssuerRole(tc.build(t, signer))
			if tc.java != "" {
				// Java accepts the certificate; Go's parser does not (see the java field).
				assert.ErrorContains(t, rErr, "failed to parse certificates")
				return
			}
			if tc.expected == "" {
				want := tc.err
				if want == "" {
					want = errUnsupportedProfile
				}
				assert.ErrorContains(t, rErr, want)
				assert.Empty(t, role)
				return
			}
			// For javaRejects cases Java's parser fails and Scala returns an error (see the javaRejects field).
			require.NoError(t, rErr)
			assert.Equal(t, tc.expected, role)
		})
	}
}

func FuzzIssuerRole(f *testing.F) {
	for _, name := range []string{"devnet/pck-issuer.der", "devnet/tcb-signer.der", "signing.der", "intel-root.der"} {
		der, err := os.ReadFile(filepath.Join("testdata", "hearth", name))
		require.NoError(f, err)
		f.Add(der)
	}
	f.Fuzz(func(t *testing.T, der []byte) {
		role, err := dcap.IssuerRole(der)
		if err != nil {
			assert.Empty(t, role)
			return
		}
		assert.Contains(t, []string{dcap.RolePCKPlatform, dcap.RolePCKProcessor, dcap.RoleTCBSigning}, role)
	})
}

// TestIssuerRoleKeyNotOnCurve checks issuers whose P-256 key is not a point on the curve. Java reads such a key
// and checks the point only when the key verifies a signature, which IssuerRole does not do, so Scala returns
// the role (checked on Temurin 21.0.13).
func TestIssuerRoleKeyNotOnCurve(t *testing.T) {
	signer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	for _, tc := range []issuerCase{
		{name: "TCB signer", subject: intelName(t, tagPrintable, "Intel SGX TCB Signing"), usage: tcbUsage,
			expected: dcap.RoleTCBSigning},
		{name: "PCK platform", subject: intelName(t, tagPrintable, "Intel SGX PCK Platform CA"), ca: true,
			usage: pckUsage, expected: dcap.RolePCKPlatform},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, kErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, kErr)
			tc.key = key
			der := tc.build(t, signer)
			point, pErr := key.PublicKey.Bytes()
			require.NoError(t, pErr)
			at := bytes.Index(der, point)
			require.Positive(t, at)
			der[at+len(point)-1] ^= 1 // The signature is not checked.
			role, rErr := dcap.IssuerRole(der)
			require.NoError(t, rErr)
			assert.Equal(t, tc.expected, role)
		})
	}
}
