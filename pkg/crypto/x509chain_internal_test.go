package crypto

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// The chain tests build a root, intermediates and a leaf for each row of the certificate table of the plan and
// for the rules taken from the JDK 21 PKIX checkers.

func testChainTime() time.Time { return time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) }

// resignSpec replaces the signature algorithm of a certificate and signs it again.
type resignSpec struct {
	oid  asn1.ObjectIdentifier
	hash crypto.Hash
}

type chainCert struct {
	template func(*x509.Certificate)
	parent   func(issuer *testIssuer) *x509.Certificate // The issuer as CreateCertificate sees it.
	resign   *resignSpec
	crl      func(crl *testCRL, cert, issuer *testIssuer) // Changes the CRL that covers the certificate.
	build    func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte
	curve    elliptic.Curve // P-256 if nil.
}

type chainSpec struct {
	root func(*x509.Certificate)
	cas  []chainCert // From the root down; nil means one plain intermediate.
	leaf chainCert
	ts   int64 // Zero means testChainTime.
}

type builtChain struct {
	certs [][]byte
	crls  [][]byte
	leaf  *testIssuer
}

func testLeafTemplate(serial int64, cn string) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"Test"}},
		NotBefore:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
}

// resignCertificate replaces the signature algorithm in both places of the certificate and signs it again.
func resignCertificate(t testing.TB, der []byte, spec resignSpec, key *ecdsa.PrivateKey) []byte {
	input := cryptobyte.String(der)
	var cert, tbs cryptobyte.String
	require.True(t, input.ReadASN1(&cert, cryptobyteasn1.SEQUENCE))
	require.True(t, cert.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE))
	var version, serial cryptobyte.String
	var hasVersion bool
	require.True(t, tbs.ReadOptionalASN1(&version, &hasVersion,
		cryptobyteasn1.Tag(0).Constructed().ContextSpecific()))
	require.True(t, tbs.ReadASN1Element(&serial, cryptobyteasn1.INTEGER))
	require.True(t, tbs.SkipASN1(cryptobyteasn1.SEQUENCE))
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		if hasVersion {
			b.AddASN1(cryptobyteasn1.Tag(0).Constructed().ContextSpecific(), func(b *cryptobyte.Builder) {
				b.AddBytes(version)
			})
		}
		b.AddBytes(serial)
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) { b.AddASN1ObjectIdentifier(spec.oid) })
		b.AddBytes(tbs)
	})
	return signTestTBS(t, b.BytesOrPanic(), spec.oid, spec.hash, key)
}

func newTestIssuerFromDER(t testing.TB, der []byte, key *ecdsa.PrivateKey) *testIssuer {
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &testIssuer{key: key, cert: cert, der: der}
}

func (c chainCert) issue(t testing.TB, tmpl *x509.Certificate, issuer *testIssuer) *testIssuer {
	curve := c.curve
	if curve == nil {
		curve = elliptic.P256()
	}
	key := newTestKey(t, curve)
	if c.build != nil {
		return newTestIssuerFromDER(t, c.build(t, key, issuer), key)
	}
	if c.template != nil {
		c.template(tmpl)
	}
	parent := issuer.cert
	if c.parent != nil {
		parent = c.parent(issuer)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, key.Public(), issuer.key)
	require.NoError(t, err)
	if c.resign != nil {
		der = resignCertificate(t, der, *c.resign, issuer.key)
	}
	return newTestIssuerFromDER(t, der, key)
}

func (s chainSpec) build(t testing.TB) builtChain {
	rootTmpl := testCATemplate(1, "Test Root")
	if s.root != nil {
		s.root(rootTmpl)
	}
	root := newTestCertificate(t, rootTmpl, newTestKey(t, elliptic.P256()))
	cas := s.cas
	if cas == nil {
		cas = []chainCert{{}}
	}
	issued := []*testIssuer{root}
	specs := make([]chainCert, 0, len(cas)+1)
	for i, ca := range cas {
		tmpl := testCATemplate(int64(10+i), "Test Mid")
		if i > 0 {
			tmpl.Subject.CommonName = "Test Mid " + string(rune('A'+i))
		}
		issued = append(issued, ca.issue(t, tmpl, issued[len(issued)-1]))
		specs = append(specs, ca)
	}
	leaf := s.leaf.issue(t, testLeafTemplate(100, "Test Leaf"), issued[len(issued)-1])
	issued = append(issued, leaf)
	specs = append(specs, s.leaf)

	r := builtChain{leaf: leaf}
	for _, cert := range slices.Backward(issued) {
		r.certs = append(r.certs, cert.der)
	}
	for i := len(issued) - 1; i >= 1; i-- {
		cert, issuer := issued[i], issued[i-1]
		crl := defaultTestCRL(issuer)
		if spec := specs[i-1]; spec.crl != nil {
			spec.crl(&crl, cert, issuer)
		}
		r.crls = append(r.crls, crl.sign(t, issuer.key))
	}
	return r
}

func withTemplate(f func(*x509.Certificate)) chainCert { return chainCert{template: f} }

func revokeEntry(at time.Time, extensions ...pkix.Extension) func(*testCRL, *testIssuer, *testIssuer) {
	return func(crl *testCRL, cert, _ *testIssuer) {
		crl.entries = append(crl.entries, testCRLEntry{
			serial: cert.cert.SerialNumber, revoked: at, extensions: extensions,
		})
	}
}

func testCriticalUnknownExtension() pkix.Extension {
	return testExtension(asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, true, []byte{0x05, 0x00})
}

// Extension value encoders.

type testPolicy struct {
	oid        asn1.ObjectIdentifier
	qualifiers bool
}

func testAnyPolicy() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, 32, 0} }
func testPolicyOID(n int) asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 2, n}
}

func testCertificatePolicies(critical bool, policies ...testPolicy) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for _, p := range policies {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1ObjectIdentifier(p.oid)
				if p.qualifiers {
					b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
						b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
							b.AddASN1ObjectIdentifier(asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 2, 1})
							b.AddASN1(cryptobyteasn1.IA5String, func(b *cryptobyte.Builder) {
								b.AddBytes([]byte("https://example.com/cps"))
							})
						})
					})
				}
			})
		}
	})
	return testExtension(oidExtensionCertificatePolicies(), critical, b.BytesOrPanic())
}

// testBERQualifierPolicies encodes a certificate policies extension with one policy whose qualifiers are in BER:
// a long form length if not critical, an indefinite length if critical.
func testBERQualifierPolicies(critical bool, oid asn1.ObjectIdentifier) pkix.Extension {
	qualifier := []byte{0x30, 0x07, 0x06, 0x01, 0x2a, 0x16, 0x02, 'a', 'b'}
	qualifiers := append([]byte{0x30, 0x81, byte(len(qualifier))}, qualifier...)
	if critical {
		qualifiers = append(append([]byte{0x30, 0x80}, qualifier...), 0, 0)
	}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1ObjectIdentifier(oid)
			b.AddBytes(qualifiers)
		})
	})
	return testExtension(oidExtensionCertificatePolicies(), critical, b.BytesOrPanic())
}

func testPolicyMappings(pairs ...asn1.ObjectIdentifier) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for i := 0; i+1 < len(pairs); i += 2 {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1ObjectIdentifier(pairs[i])
				b.AddASN1ObjectIdentifier(pairs[i+1])
			})
		}
	})
	return testExtension(oidExtensionPolicyMappings(), false, b.BytesOrPanic())
}

// testPolicyConstraints encodes the fields in the given order; a negative tag ends the list.
func testPolicyConstraints(critical bool, fields ...[2]int64) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for _, f := range fields {
			b.AddASN1Int64WithTag(f[1], cryptobyteasn1.Tag(f[0]).ContextSpecific())
		}
	})
	return testExtension(oidExtensionPolicyConstraints(), critical, b.BytesOrPanic())
}

func testInhibitAnyPolicy(critical bool, skip int64) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1Int64(skip)
	return testExtension(oidExtensionInhibitAnyPolicy(), critical, b.BytesOrPanic())
}

func testBasicConstraints(critical bool, encode func(b *cryptobyte.Builder)) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, encode)
	return testExtension(oidExtensionBasicConstraintsID(), critical, b.BytesOrPanic())
}

// testAuthorityKeyID encodes the given fields of an authority key identifier in order.
func testAuthorityKeyID(fields func(b *cryptobyte.Builder)) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, fields)
	return testExtension(oidExtensionAuthorityKeyID(), false, b.BytesOrPanic())
}

func addTestKeyID(b *cryptobyte.Builder, id []byte) {
	b.AddASN1(cryptobyteasn1.Tag(0).ContextSpecific(), func(b *cryptobyte.Builder) { b.AddBytes(id) })
}

func testCertificateIssuer(encode func(b *cryptobyte.Builder)) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, encode)
	return testExtension(oidExtensionCertificateIssuer(), true, b.BytesOrPanic())
}

func addTestDirectoryName(name []byte) func(b *cryptobyte.Builder) {
	return func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.Tag(4).Constructed().ContextSpecific(), func(b *cryptobyte.Builder) {
			b.AddBytes(name)
		})
	}
}

func testReasonCode(reason int) pkix.Extension {
	var b cryptobyte.Builder
	b.AddASN1Enum(int64(reason))
	return testExtension(asn1.ObjectIdentifier{2, 5, 29, 21}, false, b.BytesOrPanic())
}

func withExtensions(extensions ...pkix.Extension) func(*x509.Certificate) {
	return func(c *x509.Certificate) { c.ExtraExtensions = append(c.ExtraExtensions, extensions...) }
}

func midName() []byte { return testDERName("CN", "Test Mid", "O", "Test") }

func withMidName(c *x509.Certificate) { c.RawSubject = midName() }

// parentWithName returns the issuer as CreateCertificate should see it, with another encoded subject.
func parentWithName(name []byte) func(issuer *testIssuer) *x509.Certificate {
	return func(issuer *testIssuer) *x509.Certificate {
		c := *issuer.cert
		c.RawSubject = name
		return &c
	}
}

type chainCase struct {
	name string
	spec chainSpec
	err  string // The expected error text, empty for a valid chain.
}

func policyChainCases() []chainCase {
	p1, p2, p3 := testPolicyOID(1), testPolicyOID(2), testPolicyOID(3)
	requireExplicit := testPolicyConstraints(false, [2]int64{0, 0})
	return []chainCase{
		{"require explicit policy, no policies", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(requireExplicit))},
		}, "non-null policy tree required and policy tree is null"},
		{"require explicit policy, matching policies", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(requireExplicit,
				testCertificatePolicies(false, testPolicy{oid: p1})))},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}))),
		}, ""},
		{"require explicit policy, other leaf policy", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(requireExplicit,
				testCertificatePolicies(false, testPolicy{oid: p1})))},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p2}))),
		}, "non-null policy tree required and policy tree is null"},
		{"require explicit policy, anyPolicy leaf", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(requireExplicit,
				testCertificatePolicies(false, testPolicy{oid: p1})))},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
		}, ""},
		// anyPolicy after P1 in the same certificate adds an anyPolicy child next to the P1 one.
		{"require explicit policy, policy and anyPolicy, other leaf policy", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(requireExplicit,
				testCertificatePolicies(false, testPolicy{oid: p1}, testPolicy{oid: testAnyPolicy()})))},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p2}))),
		}, ""},
		// The second intermediate's anyPolicy finds the P1 child that its P1 added and adds no other one.
		{"require explicit policy, policy then policy and anyPolicy", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit, testCertificatePolicies(false, testPolicy{oid: p1}))),
				withTemplate(withExtensions(testCertificatePolicies(false,
					testPolicy{oid: p1}, testPolicy{oid: testAnyPolicy()}))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}))),
		}, ""},
		{"require explicit policy, policy then policy and anyPolicy, other leaf policy", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit, testCertificatePolicies(false, testPolicy{oid: p1}))),
				withTemplate(withExtensions(testCertificatePolicies(false,
					testPolicy{oid: p1}, testPolicy{oid: testAnyPolicy()}))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p2}))),
		}, "non-null policy tree required and policy tree is null"},
		// Go's parser does not read policy qualifiers, so they reach Gowaves in BER, which Java reads.
		{"require explicit policy, leaf policy qualifiers with a long form length", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(requireExplicit,
				testCertificatePolicies(false, testPolicy{oid: p1})))},
			leaf: withTemplate(withExtensions(testBERQualifierPolicies(false, p1))),
		}, ""},
		{"critical anyPolicy with qualifiers in an indefinite length", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testBERQualifierPolicies(true, testAnyPolicy())))},
		}, ""},
		{"critical policy with qualifiers in an indefinite length", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testBERQualifierPolicies(true, p1)))},
		}, "critical policy qualifiers present in certificate"}, // Parsed, then rejected as Java's PolicyChecker does.
		{"require explicit policy at leaf", chainSpec{
			leaf: withTemplate(withExtensions(testPolicyConstraints(false, [2]int64{0, 0}))),
		}, "non-null policy tree required and policy tree is null"},
		{"require explicit policy 1 at leaf", chainSpec{
			leaf: withTemplate(withExtensions(testPolicyConstraints(false, [2]int64{0, 1}))),
		}, ""},
		{"policy constraints fields reversed", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testPolicyConstraints(true, [2]int64{1, 5}, [2]int64{0, 0})))},
		}, "non-null policy tree required and policy tree is null"},
		{"critical policy qualifiers in intermediate", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCertificatePolicies(true,
				testPolicy{oid: p1, qualifiers: true})))},
		}, "critical policy qualifiers present in certificate"},
		{"non-critical policy qualifiers in intermediate", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCertificatePolicies(false,
				testPolicy{oid: p1, qualifiers: true})))},
		}, ""},
		{"critical anyPolicy qualifiers in intermediate", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCertificatePolicies(true,
				testPolicy{oid: testAnyPolicy(), qualifiers: true})))},
		}, ""},
		{"critical policy qualifiers in leaf after a policy", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1})))},
			leaf: withTemplate(withExtensions(testCertificatePolicies(true,
				testPolicy{oid: p1, qualifiers: true}))),
		}, "critical policy qualifiers present in certificate"},
		{"critical policy qualifiers in leaf with an empty tree", chainSpec{
			leaf: withTemplate(withExtensions(testCertificatePolicies(true,
				testPolicy{oid: p1, qualifiers: true}))),
		}, ""},
		{"critical policy qualifiers in root", chainSpec{
			root: withExtensions(testCertificatePolicies(true, testPolicy{oid: p1, qualifiers: true})),
		}, ""},
		{"policy mapping from anyPolicy", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}),
				testPolicyMappings(testAnyPolicy(), p2)))},
		}, "encountered an issuerDomainPolicy of ANY_POLICY"},
		{"policy mapping to anyPolicy", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}),
				testPolicyMappings(p1, testAnyPolicy())))},
		}, "encountered a subjectDomainPolicy of ANY_POLICY"},
		{"policy mapping from anyPolicy with an empty tree", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testPolicyMappings(testAnyPolicy(), p2)))},
		}, ""},
		{"policy mapping", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit, testCertificatePolicies(false, testPolicy{oid: p1}))),
				withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}),
					testPolicyMappings(p1, p3))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p3}))),
		}, ""},
		{"policy mapping from anyPolicy node", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit,
					testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
				withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}),
					testPolicyMappings(p1, p3))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p3}))),
		}, ""},
		{"policy mapping inhibited", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(testPolicyConstraints(false, [2]int64{0, 0}, [2]int64{1, 0}),
					testCertificatePolicies(false, testPolicy{oid: p1}))),
				withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}),
					testPolicyMappings(p1, p3))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p3}))),
		}, "non-null policy tree required and policy tree is null"},
		{"anyPolicy inhibited", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit, testInhibitAnyPolicy(true, 0),
					testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
				withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
			},
		}, "non-null policy tree required and policy tree is null"},
		{"anyPolicy not inhibited", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit, testInhibitAnyPolicy(true, 1),
					testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
				withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}))),
		}, ""},
		{"non-critical inhibit anyPolicy is ignored", chainSpec{
			cas: []chainCert{
				withTemplate(withExtensions(requireExplicit, testInhibitAnyPolicy(false, 0),
					testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
				withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: testAnyPolicy()}))),
			},
			leaf: withTemplate(withExtensions(testCertificatePolicies(false, testPolicy{oid: p1}))),
		}, ""},
	}
}

func revocationChainCases() []chainCase {
	past, future := testChainTime().Add(-time.Hour), testChainTime().Add(time.Hour)
	const removeFromCRL = 8
	return []chainCase{
		{"leaf revoked", chainSpec{leaf: chainCert{crl: revokeEntry(past)}}, "certificate is revoked"},
		{"leaf revoked at the timestamp", chainSpec{leaf: chainCert{crl: revokeEntry(testChainTime())}},
			"certificate is revoked"},
		{"leaf revoked in the future", chainSpec{leaf: chainCert{crl: revokeEntry(future)}}, ""},
		{"leaf entry with removeFromCRL", chainSpec{
			leaf: chainCert{crl: revokeEntry(past, testReasonCode(removeFromCRL))},
		}, "certificate is revoked"},
		{"CRL entry with unknown critical extension", chainSpec{
			leaf: chainCert{crl: revokeEntry(future, testCriticalUnknownExtension())},
		}, ""},
		{"intermediate revoked", chainSpec{cas: []chainCert{{crl: revokeEntry(past)}}}, "certificate is revoked"},
		{"other serial revoked", chainSpec{leaf: chainCert{crl: func(crl *testCRL, _, _ *testIssuer) {
			crl.entries = append(crl.entries, testCRLEntry{serial: big.NewInt(101), revoked: past})
		}}}, ""},
		{"last duplicate entry is in the future", chainSpec{leaf: chainCert{crl: func(crl *testCRL, c, _ *testIssuer) {
			crl.entries = append(crl.entries,
				testCRLEntry{serial: c.cert.SerialNumber, revoked: past},
				testCRLEntry{serial: c.cert.SerialNumber, revoked: future})
		}}}, ""},
		{"last duplicate entry is in the past", chainSpec{leaf: chainCert{crl: func(crl *testCRL, c, _ *testIssuer) {
			crl.entries = append(crl.entries,
				testCRLEntry{serial: c.cert.SerialNumber, revoked: future},
				testCRLEntry{serial: c.cert.SerialNumber, revoked: past})
		}}}, "certificate is revoked"},
		{"entry of another certificate issuer", chainSpec{leaf: chainCert{crl: func(crl *testCRL, c, _ *testIssuer) {
			crl.entries = append(crl.entries,
				testCRLEntry{serial: big.NewInt(1), revoked: past, extensions: []pkix.Extension{
					testCertificateIssuer(addTestDirectoryName(testDERName("CN", "Other CA")))}},
				testCRLEntry{serial: c.cert.SerialNumber, revoked: past})
		}}}, ""},
		{"entry of the issuer in the same form", chainSpec{
			cas:  []chainCert{withTemplate(withMidName)},
			leaf: chainCert{crl: revokeEntry(past, testCertificateIssuer(addTestDirectoryName(midName())))},
		}, "certificate is revoked"},
		{"entry of the issuer in another letter case", chainSpec{
			cas: []chainCert{withTemplate(withMidName)},
			leaf: chainCert{crl: revokeEntry(past, testCertificateIssuer(
				addTestDirectoryName(testDERName("CN", "TEST  MID", "O", "test"))))},
		}, ""},
		{"entry of the issuer in a PrintableString", chainSpec{
			cas: []chainCert{withTemplate(withMidName)},
			leaf: chainCert{crl: revokeEntry(past, testCertificateIssuer(
				addTestDirectoryName(testPrintableName("CN", "Test Mid", "O", "Test"))))},
		}, "certificate is revoked"},
		{"leaf issuer in another letter case than the CRL", chainSpec{
			cas:  []chainCert{withTemplate(withMidName)},
			leaf: chainCert{parent: parentWithName(testDERName("CN", "TEST MID", "O", "Test")), crl: revokeEntry(past)},
		}, ""},
		{"certificate issuer without directory name", chainSpec{
			leaf: chainCert{crl: revokeEntry(future, testCertificateIssuer(func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.Tag(2).ContextSpecific(), func(b *cryptobyte.Builder) {
					b.AddBytes([]byte("ca.example.com"))
				})
			}))},
		}, "failed to parse CRL: CertificateIssuer field does not contain an X.500 DN"},
		{"certificate issuer with directory name second", chainSpec{
			leaf: chainCert{crl: revokeEntry(future, testCertificateIssuer(func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.Tag(2).ContextSpecific(), func(b *cryptobyte.Builder) {
					b.AddBytes([]byte("ca.example.com"))
				})
				addTestDirectoryName(midName())(b)
			}))},
		}, "failed to parse CRL: CertificateIssuer field does not contain an X.500 DN"},
		{"CRL with unknown critical extension", chainSpec{leaf: chainCert{crl: func(crl *testCRL, _, _ *testIssuer) {
			crl.extensions = append(crl.extensions, testCriticalUnknownExtension())
		}}}, "expected a full, unscoped CRL"},
		{"CRL signed with ECDSA SHA-384", chainSpec{leaf: chainCert{crl: func(crl *testCRL, _, _ *testIssuer) {
			crl.algorithm, crl.hash = testOIDECDSAWithSHA384(), crypto.SHA384
		}}}, "expected an ECDSA-SHA256 CRL signature"},
		{"CRL number 2^159-1", chainSpec{leaf: chainCert{crl: func(crl *testCRL, _, _ *testIssuer) {
			n := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 159), big.NewInt(1))
			crl.extensions = []pkix.Extension{testCRLNumber(n)}
		}}}, ""},
		{"CRL outside its window", chainSpec{leaf: chainCert{crl: func(crl *testCRL, _, _ *testIssuer) {
			crl.nextUpdate = testChainTime().Add(-time.Second)
		}}}, "CRL is outside its validity window"},
	}
}

func basicChainCases() []chainCase {
	ts := testChainTime()
	sha1 := resignSpec{oid: asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 1}, hash: crypto.SHA1}
	sha224 := resignSpec{oid: asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 1}, hash: crypto.SHA224}
	sha3 := resignSpec{oid: asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 3, 10}, hash: crypto.SHA256}
	pathLenZero := func(c *x509.Certificate) { c.MaxPathLen, c.MaxPathLenZero = 0, true }
	return []chainCase{
		{"correct chain", chainSpec{}, ""},
		{"root expired", chainSpec{root: func(c *x509.Certificate) { c.NotAfter = ts.Add(-time.Hour) }}, ""},
		{"root not a CA", chainSpec{root: func(c *x509.Certificate) { c.IsCA = false }}, ""},
		{"root without basic constraints or key usage", chainSpec{root: func(c *x509.Certificate) {
			c.BasicConstraintsValid, c.IsCA, c.KeyUsage = false, false, 0
		}}, ""},
		{"root key usage without certificate signing", chainSpec{root: func(c *x509.Certificate) {
			c.KeyUsage = x509.KeyUsageCRLSign
		}}, ""},
		{"root path length 0", chainSpec{root: pathLenZero}, ""},
		{"root with unknown critical extension", chainSpec{root: withExtensions(testCriticalUnknownExtension())}, ""},
		{"intermediate not yet valid", chainSpec{cas: []chainCert{withTemplate(func(c *x509.Certificate) {
			c.NotBefore = ts.Add(time.Second)
		})}}, "validity check failed"},
		{"intermediate valid from the timestamp", chainSpec{cas: []chainCert{withTemplate(func(c *x509.Certificate) {
			c.NotBefore = ts
		})}}, ""},
		{"leaf expired", chainSpec{leaf: withTemplate(func(c *x509.Certificate) {
			c.NotAfter = ts.Add(-time.Second)
		})}, "validity check failed"},
		{"leaf valid until the timestamp", chainSpec{leaf: withTemplate(func(c *x509.Certificate) {
			c.NotAfter = ts
		})}, ""},
		{"leaf expired one millisecond ago", chainSpec{
			leaf: withTemplate(func(c *x509.Certificate) { c.NotAfter = ts }),
			ts:   ts.UnixMilli() + 1,
		}, "validity check failed"},
		{"intermediate without basic constraints", chainSpec{cas: []chainCert{withTemplate(func(c *x509.Certificate) {
			c.BasicConstraintsValid, c.IsCA = false, false
		})}}, "basic constraints check failed: this is not a CA certificate"},
		{"intermediate not a CA", chainSpec{cas: []chainCert{withTemplate(func(c *x509.Certificate) {
			c.IsCA = false
		})}}, "basic constraints check failed: this is not a CA certificate"},
		{"intermediate without key usage", chainSpec{cas: []chainCert{withTemplate(func(c *x509.Certificate) {
			c.KeyUsage = 0
		})}}, ""},
		{"intermediate key usage without certificate signing", chainSpec{
			cas: []chainCert{withTemplate(func(c *x509.Certificate) { c.KeyUsage = x509.KeyUsageCRLSign })},
		}, "CA key usage check failed: keyCertSign bit is not set"},
		{"intermediate key usage without CRL signing", chainSpec{
			cas: []chainCert{withTemplate(func(c *x509.Certificate) { c.KeyUsage = x509.KeyUsageCertSign })},
		}, "certificate does not allow CRL signing"},
		{"intermediate path length 0", chainSpec{cas: []chainCert{withTemplate(pathLenZero)}}, ""},
		{"path length violated", chainSpec{cas: []chainCert{withTemplate(pathLenZero), {}}},
			"basic constraints check failed: pathLenConstraint violated"},
		{"path length 1 with two intermediates", chainSpec{cas: []chainCert{
			withTemplate(func(c *x509.Certificate) { c.MaxPathLen = 1 }), {},
		}}, ""},
		{"self-issued intermediate does not count", chainSpec{cas: []chainCert{
			withTemplate(func(c *x509.Certificate) { pathLenZero(c); withMidName(c) }),
			withTemplate(withMidName),
		}}, ""},
		{"path length 1 with three intermediates", chainSpec{cas: []chainCert{
			withTemplate(withExtensions(testBasicConstraints(true, func(b *cryptobyte.Builder) {
				b.AddASN1Boolean(true)
				b.AddASN1Int64(1)
			}))),
			{}, {},
		}}, "basic constraints check failed: pathLenConstraint violated"},
		{"intermediate with unknown critical extension", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testCriticalUnknownExtension()))},
		}, "unrecognized critical extension(s)"},
		{"leaf with unknown critical extension", chainSpec{
			leaf: withTemplate(withExtensions(testCriticalUnknownExtension())),
		}, "unrecognized critical extension(s)"},
		{"leaf with critical private key usage period", chainSpec{
			leaf: withTemplate(withExtensions(testExtension(asn1.ObjectIdentifier{2, 5, 29, 16}, true,
				[]byte{0x30, 0x00}))),
		}, "unrecognized critical extension(s)"},
		{"leaf with extended key usage", chainSpec{leaf: withTemplate(func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageCodeSigning}
		})}, ""},
		{"leaf with critical subject alternative name", chainSpec{leaf: withTemplate(func(c *x509.Certificate) {
			c.Subject = pkix.Name{}
			c.DNSNames = []string{"leaf.example.com"}
		})}, ""},
		{"intermediate signed with ECDSA SHA-384", chainSpec{cas: []chainCert{withTemplate(func(c *x509.Certificate) {
			c.SignatureAlgorithm = x509.ECDSAWithSHA384
		})}}, ""},
		{"leaf signed with ECDSA SHA-512", chainSpec{leaf: withTemplate(func(c *x509.Certificate) {
			c.SignatureAlgorithm = x509.ECDSAWithSHA512
		})}, ""},
		{"intermediate signed with ECDSA SHA-1", chainSpec{cas: []chainCert{{resign: &sha1}}}, ""},
		{"leaf signed with ECDSA SHA-224", chainSpec{leaf: chainCert{resign: &sha224}}, ""},
		{"leaf signed with ECDSA SHA3-256", chainSpec{leaf: chainCert{resign: &sha3}},
			"signature check failed: unsupported algorithm 2.16.840.1.101.3.4.3.10"},
		{"leaf signed by another key", chainSpec{leaf: chainCert{build: func(t testing.TB, key *ecdsa.PrivateKey,
			issuer *testIssuer) []byte {
			tmpl := testLeafTemplate(100, "Test Leaf")
			other := newTestKey(t, elliptic.P256())
			parent := *issuer.cert
			parent.PublicKey = other.Public()
			der, err := x509.CreateCertificate(rand.Reader, tmpl, &parent, key.Public(), other)
			require.NoError(t, err)
			return der
		}}}, "signature check failed"},
		{"leaf with a P-384 key", chainSpec{leaf: chainCert{curve: elliptic.P384()}}, "expected P-256 certificate keys"},
		{"issuer name differs in letter case and spaces", chainSpec{
			cas:  []chainCert{withTemplate(withMidName)},
			leaf: chainCert{parent: parentWithName(testDERName("CN", "TEST   mid", "O", " test "))},
		}, ""},
		{"issuer name differs", chainSpec{
			cas:  []chainCert{withTemplate(withMidName)},
			leaf: chainCert{parent: parentWithName(testDERName("CN", "Test Mid2", "O", "Test"))},
		}, "subject/issuer name chaining check failed"},
		{"name constraints are not evaluated", chainSpec{
			cas: []chainCert{withTemplate(func(c *x509.Certificate) {
				c.PermittedDNSDomainsCritical = true
				c.PermittedDNSDomains = []string{"example.com"}
			})},
			leaf: withTemplate(func(c *x509.Certificate) { c.DNSNames = []string{"leaf.example.org"} }),
		}, ""},
	}
}

func anchorChainCases() []chainCase {
	return []chainCase{
		{"authority key identifier differs from root", chainSpec{cas: []chainCert{{
			parent: func(issuer *testIssuer) *x509.Certificate {
				c := *issuer.cert
				c.SubjectKeyId = []byte{1, 2, 3}
				return &c
			},
		}}}, "path does not chain with any of the trust anchors"},
		{"authority key identifier and root without one", chainSpec{
			root: func(c *x509.Certificate) { c.IsCA = false },
			cas: []chainCert{withTemplate(withExtensions(testAuthorityKeyID(func(b *cryptobyte.Builder) {
				addTestKeyID(b, []byte{1, 2, 3})
			})))},
		}, ""},
		{"authority serial differs from root", chainSpec{cas: []chainCert{{
			build: func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte {
				return issueWithAuthoritySerial(t, key, issuer, big.NewInt(999))
			},
		}}}, "path does not chain with any of the trust anchors"},
		{"authority serial equals root serial", chainSpec{cas: []chainCert{{
			build: func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte {
				return issueWithAuthoritySerial(t, key, issuer, issuer.cert.SerialNumber)
			},
		}}}, ""},
		{"authority key identifier Java cannot parse", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testAuthorityKeyID(func(b *cryptobyte.Builder) {
				addTestKeyID(b, []byte{1, 2, 3})
				addTestKeyID(b, []byte{4, 5, 6})
			})))},
		}, ""},
		// Go's parser reads only a leading key identifier, so these fields reach Gowaves in BER, which Java reads.
		{"authority key identifier with a BER serial differs from root", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testAuthorityKeyID(func(b *cryptobyte.Builder) {
				addTestKeyID(b, []byte{1, 2, 3})
				b.AddBytes([]byte{0x82, 0x02, 0x00, 0x01}) // Serial 1 with a redundant leading zero.
			})))},
		}, "path does not chain with any of the trust anchors"},
		{"authority key identifier after a serial with a long form length differs from root", chainSpec{
			cas: []chainCert{withTemplate(withExtensions(testAuthorityKeyID(func(b *cryptobyte.Builder) {
				b.AddBytes([]byte{0x82, 0x81, 0x01, 0x01})
				addTestKeyID(b, []byte{1, 2, 3})
			})))},
		}, "path does not chain with any of the trust anchors"},
		{"authority serial with a long form length equals root serial", chainSpec{cas: []chainCert{{
			build: func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte {
				return issueWithBERAuthoritySerial(t, key, issuer, issuer.cert.SerialNumber)
			},
		}}}, ""},
		{"authority serial with a long form length differs from root serial", chainSpec{cas: []chainCert{{
			build: func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte {
				return issueWithBERAuthoritySerial(t, key, issuer, big.NewInt(999))
			},
		}}}, "path does not chain with any of the trust anchors"},
		{"self-issued v1 intermediate", chainSpec{cas: []chainCert{{
			build: func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte {
				return testTBSCertificate{version: 1, issuer: issuer.cert.RawSubject,
					subject: issuer.cert.RawSubject, key: key}.sign(t, issuer.key)
			},
		}}}, ""},
		{"v1 intermediate", chainSpec{cas: []chainCert{{
			build: func(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer) []byte {
				return testTBSCertificate{version: 1, issuer: issuer.cert.RawSubject,
					subject: midName(), key: key}.sign(t, issuer.key)
			},
		}}}, "basic constraints check failed: this is not a CA certificate"},
	}
}

func issueWithAuthoritySerial(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer, serial *big.Int) []byte {
	tmpl := testCATemplate(10, "Test Mid")
	tmpl.ExtraExtensions = []pkix.Extension{testAuthorityKeyID(func(b *cryptobyte.Builder) {
		addTestKeyID(b, issuer.cert.SubjectKeyId)
		b.AddASN1(cryptobyteasn1.Tag(1).Constructed().ContextSpecific(), addTestDirectoryName(issuer.cert.RawIssuer))
		b.AddASN1(cryptobyteasn1.Tag(2).ContextSpecific(), func(b *cryptobyte.Builder) {
			b.AddBytes(testIntegerContent(t, serial))
		})
	})}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer.cert, key.Public(), issuer.key)
	require.NoError(t, err)
	return der
}

// issueWithBERAuthoritySerial issues an intermediate whose authority key identifier holds the right key
// identifier and the serial in a long form length.
func issueWithBERAuthoritySerial(t testing.TB, key *ecdsa.PrivateKey, issuer *testIssuer, serial *big.Int) []byte {
	tmpl := testCATemplate(10, "Test Mid")
	content := testIntegerContent(t, serial)
	tmpl.ExtraExtensions = []pkix.Extension{testAuthorityKeyID(func(b *cryptobyte.Builder) {
		addTestKeyID(b, issuer.cert.SubjectKeyId)
		b.AddBytes([]byte{0x82, 0x84, 0, 0, 0, byte(len(content))})
		b.AddBytes(content)
	})}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, issuer.cert, key.Public(), issuer.key)
	require.NoError(t, err)
	return der
}

// testIntegerContent returns the content octets of the DER INTEGER of n.
func testIntegerContent(t testing.TB, n *big.Int) []byte {
	var b cryptobyte.Builder
	b.AddASN1BigInt(n)
	s := cryptobyte.String(b.BytesOrPanic())
	var content cryptobyte.String
	require.True(t, s.ReadASN1(&content, cryptobyteasn1.INTEGER))
	return content
}

func TestValidateCertificateChainOfflineGenerated(t *testing.T) {
	var cases []chainCase
	cases = append(cases, basicChainCases()...)
	cases = append(cases, anchorChainCases()...)
	cases = append(cases, revocationChainCases()...)
	cases = append(cases, policyChainCases()...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := tc.spec.build(t)
			ts := tc.spec.ts
			if ts == 0 {
				ts = testChainTime().UnixMilli()
			}
			key, err := ValidateCertificateChainOffline(chain.certs, chain.crls, ts)
			if tc.err != "" {
				assert.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, p256PublicKeyBytes(chain.leaf.cert), key)
			assert.Len(t, key, 64)
		})
	}
}

func TestValidateCertificateChainOfflineSingleCertificate(t *testing.T) {
	ts := testChainTime()
	for name, mutate := range map[string]func(*x509.Certificate){
		"valid":     func(*x509.Certificate) {},
		"expired":   func(c *x509.Certificate) { c.NotAfter = ts.Add(-time.Hour) },
		"not a CA":  func(c *x509.Certificate) { c.IsCA = false },
		"no BC":     func(c *x509.Certificate) { c.BasicConstraintsValid, c.IsCA = false, false },
		"critical":  withExtensions(testCriticalUnknownExtension()),
		"not yet":   func(c *x509.Certificate) { c.NotBefore = ts.Add(time.Hour) },
		"issued by": func(c *x509.Certificate) { c.Subject.CommonName = "Other" },
	} {
		t.Run(name, func(t *testing.T) {
			tmpl := testCATemplate(1, "Single")
			mutate(tmpl)
			cert := newTestCertificate(t, tmpl, newTestKey(t, elliptic.P256()))
			key, err := ValidateCertificateChainOffline([][]byte{cert.der}, nil, ts.UnixMilli())
			require.NoError(t, err)
			assert.Equal(t, p256PublicKeyBytes(cert.cert), key)
		})
	}
	t.Run("P-384", func(t *testing.T) {
		cert := newTestCertificate(t, testCATemplate(1, "Single"), newTestKey(t, elliptic.P384()))
		_, err := ValidateCertificateChainOffline([][]byte{cert.der}, nil, ts.UnixMilli())
		assert.Error(t, err)
	})
	t.Run("not DER", func(t *testing.T) {
		cert := newTestCertificate(t, testCATemplate(1, "Single"), newTestKey(t, elliptic.P256()))
		_, err := ValidateCertificateChainOffline([][]byte{append(cert.der, 0)}, nil, ts.UnixMilli())
		assert.Error(t, err)
	})
}

func TestValidateCertificateChainOfflineBlockedCertificates(t *testing.T) {
	chain := chainSpec{}.build(t)
	ts := testChainTime().UnixMilli()
	for _, der := range chain.certs {
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		assert.False(t, isJavaBlockedCertificate(cert))
	}
	_, err := ValidateCertificateChainOffline(chain.certs, chain.crls, ts)
	require.NoError(t, err)
	for i := range chain.certs {
		blocked := func(c *x509.Certificate) bool { return bytes.Equal(c.Raw, chain.certs[i]) }
		_, bErr := validateCertificateChainOffline(chain.certs, chain.crls, ts, blocked)
		if i == len(chain.certs)-1 {
			assert.ErrorContains(t, bErr, "trust anchor is untrusted")
			_, sErr := validateCertificateChainOffline(chain.certs[i:], nil, ts, blocked)
			assert.ErrorContains(t, sErr, "trust anchor is untrusted")
		} else {
			assert.ErrorContains(t, bErr, "certificate is untrusted", "certificate %d", i)
		}
	}
}

func TestJavaBlockedCertificateFingerprints(t *testing.T) {
	// SHA-256 of lib/security/blocked.certs of Temurin 21.0.13, which is the line "Algorithm=SHA-256" followed by
	// one fingerprint per line.
	const digest = "96572f243f31c2ef81a6e627542e596f6a9295cff3c7ae095c1b595cb1457ded"
	fps := javaBlockedCertificateFingerprints()
	file := "Algorithm=SHA-256\n" + strings.Join(fps, "\n") + "\n"
	sum := sha256.Sum256([]byte(file))
	assert.Equal(t, digest, hex.EncodeToString(sum[:]))
	for _, fp := range fps {
		b, err := hex.DecodeString(fp)
		require.NoError(t, err)
		assert.True(t, isJavaBlockedFingerprint([sha256.Size]byte(b)), fp)
		b[0] ^= 1
		assert.False(t, isJavaBlockedFingerprint([sha256.Size]byte(b)), fp)
	}
}

func TestValidateCertificateChainOfflineSizes(t *testing.T) {
	chain := chainSpec{cas: []chainCert{{}, {}, {}}}.build(t)
	ts := testChainTime().UnixMilli()
	_, err := ValidateCertificateChainOffline(chain.certs, chain.crls, ts)
	require.NoError(t, err, "five certificates")

	const sizeErr = "invalid certificate chain or CRL input sizes"
	six := chainSpec{cas: []chainCert{{}, {}, {}, {}}}.build(t)
	// Buffers of zeros do not parse, so an error other than sizeErr shows that the size passed the check.
	big4096, big32768 := make([]byte, maxOfflineCertificateSize), make([]byte, maxOfflineCRLSize)
	big4097, big32769 := make([]byte, maxOfflineCertificateSize+1), make([]byte, maxOfflineCRLSize+1)
	for name, tc := range map[string]struct {
		certs, crls [][]byte
		sizeErr     bool
	}{
		"no certificates":          {nil, nil, true},
		"six certificates":         {six.certs, six.crls, true},
		"one CRL too many":         {chain.certs, append(append([][]byte{}, chain.crls...), chain.crls[0]), true},
		"one CRL too few":          {chain.certs, chain.crls[1:], true},
		"certificate at the limit": {append([][]byte{big4096}, chain.certs[1:]...), chain.crls, false},
		"certificate too large":    {append([][]byte{big4097}, chain.certs[1:]...), chain.crls, true},
		"CRL at the limit":         {chain.certs, append([][]byte{big32768}, chain.crls[1:]...), false},
		"CRL too large":            {chain.certs, append([][]byte{big32769}, chain.crls[1:]...), true},
		"single with CRL":          {chain.certs[4:], chain.crls[:1], true},
		"CRL for another position": {chain.certs, append([][]byte{chain.crls[1], chain.crls[0]}, chain.crls[2:]...), false},
	} {
		t.Run(name, func(t *testing.T) {
			_, sErr := ValidateCertificateChainOffline(tc.certs, tc.crls, ts)
			require.Error(t, sErr)
			if tc.sizeErr {
				assert.EqualError(t, sErr, sizeErr)
			} else {
				assert.NotEqual(t, sizeErr, sErr.Error())
			}
		})
	}
}

func TestValidateCRLCertificateIssuer(t *testing.T) {
	issuer := newTestCertificate(t, testCATemplate(1, "Test CA"), newTestKey(t, elliptic.P256()))
	ts := testChainTime().UnixMilli()
	for name, tc := range map[string]struct {
		ext pkix.Extension
		ok  bool
	}{
		"directory name": {testCertificateIssuer(addTestDirectoryName(testDERName("CN", "Other"))), true},
		"DNS name": {testCertificateIssuer(func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.Tag(2).ContextSpecific(), func(b *cryptobyte.Builder) { b.AddBytes([]byte("a")) })
		}), false},
		"empty":    {testCertificateIssuer(func(*cryptobyte.Builder) {}), false},
		"bad name": {testCertificateIssuer(addTestDirectoryName([]byte{0x30, 0x03, 0x31, 0x01, 0x00})), false},
	} {
		t.Run(name, func(t *testing.T) {
			crl := defaultTestCRL(issuer)
			crl.entries = []testCRLEntry{{serial: big.NewInt(5), revoked: testChainTime(),
				extensions: []pkix.Extension{tc.ext}}}
			_, err := ValidateCRL(crl.sign(t, issuer.key), issuer.der, ts)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestParseDERCertificateJavaPathExtensions(t *testing.T) {
	for name, tc := range map[string]struct {
		ext pkix.Extension
		ok  bool
	}{
		"critical path length above int": {testBasicConstraints(true, func(b *cryptobyte.Builder) {
			b.AddASN1Boolean(true)
			b.AddASN1Int64(math.MaxInt32 + 1)
		}), false},
		"non-critical path length above int": {testBasicConstraints(false, func(b *cryptobyte.Builder) {
			b.AddASN1Boolean(true)
			b.AddASN1Int64(math.MaxInt32 + 1)
		}), true},
		"critical basic constraints with octet string after cA": {testBasicConstraints(true,
			func(b *cryptobyte.Builder) {
				b.AddASN1Boolean(true)
				b.AddASN1OctetString([]byte{1})
			}), false},
		"critical inhibit anyPolicy -1":     {testInhibitAnyPolicy(true, -1), true},
		"critical inhibit anyPolicy -2":     {testInhibitAnyPolicy(true, -2), false},
		"non-critical inhibit anyPolicy -2": {testInhibitAnyPolicy(false, -2), true},
		"critical policy constraints duplicate": {testPolicyConstraints(true, [2]int64{0, 1}, [2]int64{0, 2}),
			false},
		"critical policy constraints reversed": {testPolicyConstraints(true, [2]int64{1, 1}, [2]int64{0, 2}),
			true},
		"critical policy constraints empty": {testPolicyConstraints(true), true},
		// Go's x509 parser reads only the leading [1], so the BER [0] after it reaches Gowaves; Java accepts it.
		"critical policy constraints with a BER field after the DER ones": {testExtension(
			oidExtensionPolicyConstraints(), true, []byte{0x30, 0x07, 0x81, 0x01, 0x05, 0x80, 0x02, 0x00, 0x00}), true},
		"critical policy constraints with a BER duplicate after -1": {testExtension(
			oidExtensionPolicyConstraints(), true, []byte{0x30, 0x07, 0x80, 0x01, 0xff, 0x80, 0x81, 0x01, 0x00}), true},
		"critical policies with empty qualifiers": {testExtension(oidExtensionCertificatePolicies(), true,
			[]byte{0x30, 0x07, 0x30, 0x05, 0x06, 0x01, 0x2a, 0x30, 0x00}), false},
		"non-critical policies with empty qualifiers": {testExtension(oidExtensionCertificatePolicies(), false,
			[]byte{0x30, 0x07, 0x30, 0x05, 0x06, 0x01, 0x2a, 0x30, 0x00}), true},
		"critical policies with qualifiers": {testCertificatePolicies(true,
			testPolicy{oid: testPolicyOID(1), qualifiers: true}), true},
	} {
		t.Run(name, func(t *testing.T) {
			tmpl := testCATemplate(1, "Test CA")
			tmpl.BasicConstraintsValid = false
			tmpl.ExtraExtensions = []pkix.Extension{tc.ext}
			key := newTestKey(t, elliptic.P256())
			der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
			require.NoError(t, err)
			_, err = ParseDERCertificate(der)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestParseJavaBasicConstraints(t *testing.T) {
	encode := func(f func(b *cryptobyte.Builder)) []byte {
		var b cryptobyte.Builder
		b.AddASN1(cryptobyteasn1.SEQUENCE, f)
		return b.BytesOrPanic()
	}
	for name, tc := range map[string]struct {
		value []byte
		want  int
		ok    bool
	}{
		"empty":         {encode(func(*cryptobyte.Builder) {}), -1, true},
		"cA":            {encode(func(b *cryptobyte.Builder) { b.AddASN1Boolean(true) }), math.MaxInt32, true},
		"not cA":        {encode(func(b *cryptobyte.Builder) { b.AddASN1Boolean(false) }), -1, true},
		"path length 3": {encode(func(b *cryptobyte.Builder) { b.AddASN1Boolean(true); b.AddASN1Int64(3) }), 3, true},
		"negative": {encode(func(b *cryptobyte.Builder) { b.AddASN1Boolean(true); b.AddASN1Int64(-5) }),
			-5, true},
		"only path length": {encode(func(b *cryptobyte.Builder) { b.AddASN1Int64(3) }), -1, true},
		"not cA, bad path length": {encode(func(b *cryptobyte.Builder) {
			b.AddASN1Boolean(false)
			b.AddASN1OctetString(nil)
		}), 0, false},
		"trailing": {append(encode(func(b *cryptobyte.Builder) { b.AddASN1Boolean(true) }), 0), 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := parseJavaBasicConstraints(tc.value)
			assert.Equal(t, tc.ok, ok)
			if ok {
				assert.Equal(t, tc.want, got)
			}
		})
	}
}

// pemCertificates returns the DER of every PEM certificate inside the data.
func pemCertificates(data []byte) [][]byte {
	var r [][]byte
	for {
		i := bytes.Index(data, []byte("-----BEGIN CERTIFICATE-----"))
		if i < 0 {
			return r
		}
		block, rest := pem.Decode(data[i:])
		if block == nil {
			return r
		}
		r = append(r, block.Bytes)
		data = rest
	}
}

func TestValidateCertificateChainOfflineFixtures(t *testing.T) {
	at := func(s string) int64 {
		ts, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return ts.UnixMilli()
	}
	maxChain := pemCertificates(readHearthFixture(t, "max-collateral/synthetic.quote"))
	require.Len(t, maxChain, 3)
	for _, tc := range []struct {
		name  string
		certs [][]byte
		crls  [][]byte
		ts    int64
		err   string // Empty if the chain is valid.
	}{
		{"dstack TCB signer", [][]byte{readHearthFixture(t, "dstack-v3/tcb-signer.der"),
			readHearthFixture(t, "dstack-v3/root.der")},
			[][]byte{readHearthFixture(t, "dstack-v3/root-crl.der")}, at("2026-12-11T00:00:00Z"), ""},
		{"dstack TCB signer after the CRL", [][]byte{readHearthFixture(t, "dstack-v3/tcb-signer.der"),
			readHearthFixture(t, "dstack-v3/root.der")},
			[][]byte{readHearthFixture(t, "dstack-v3/root-crl.der")}, at("2027-03-01T00:00:00Z"),
			"CRL is outside its validity window"},
		{"test PCK CA", [][]byte{readHearthFixture(t, "test-pck-ca.der"), readHearthFixture(t, "test-root.der")},
			[][]byte{readHearthFixture(t, "test-root-crl.der")}, at("2026-12-01T00:00:00Z"), ""},
		{"test PCK CA revoked", [][]byte{readHearthFixture(t, "test-pck-ca.der"),
			readHearthFixture(t, "test-root.der")},
			[][]byte{readHearthFixture(t, "test-root-crl-revoked.der")}, at("2026-12-01T00:00:00Z"),
			"certificate is revoked"},
		{"max collateral TCB signer", [][]byte{readHearthFixture(t, "max-collateral/signer.der"),
			readHearthFixture(t, "max-collateral/root.der")},
			[][]byte{readHearthFixture(t, "max-collateral/root-crl.der")}, at("2026-12-01T00:00:00Z"), ""},
		{"max collateral PCK chain", maxChain,
			[][]byte{readHearthFixture(t, "max-collateral/pck-crl.der"),
				readHearthFixture(t, "max-collateral/root-crl.der")}, at("2026-12-01T00:00:00Z"), ""},
		// Scala CollateralRegistrationTest renews the root CRL to revoke the first TCB signer; the renewed CRL
		// holds more than 1500 entries.
		{"crl-renewal signer 1 with the initial CRL", [][]byte{readHearthFixture(t, "crl-renewal/signer1.der"),
			readHearthFixture(t, "crl-renewal/root.der")},
			[][]byte{readHearthFixture(t, "crl-renewal/initial.der")}, at("2026-11-25T00:00:00Z"), ""},
		{"crl-renewal signer 1 revoked", [][]byte{readHearthFixture(t, "crl-renewal/signer1.der"),
			readHearthFixture(t, "crl-renewal/root.der")},
			[][]byte{readHearthFixture(t, "crl-renewal/signer-revoked.der")}, at("2026-11-25T00:00:00Z"),
			"certificate is revoked"},
		{"crl-renewal signer 1 revoked by the renewed CRL", [][]byte{readHearthFixture(t, "crl-renewal/signer1.der"),
			readHearthFixture(t, "crl-renewal/root.der")},
			[][]byte{readHearthFixture(t, "crl-renewal/renewed.der")}, at("2026-11-25T00:00:00Z"),
			"certificate is revoked"},
		{"crl-renewal signer 2 with the renewed CRL", [][]byte{readHearthFixture(t, "crl-renewal/signer2.der"),
			readHearthFixture(t, "crl-renewal/root.der")},
			[][]byte{readHearthFixture(t, "crl-renewal/renewed.der")}, at("2026-11-25T00:00:00Z"), ""},
		{"max collateral PCK chain with swapped CRLs", maxChain,
			[][]byte{readHearthFixture(t, "max-collateral/root-crl.der"),
				readHearthFixture(t, "max-collateral/pck-crl.der")}, at("2026-12-01T00:00:00Z"),
			"CRL issuer does not match the certificate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, crl := range tc.crls {
				require.LessOrEqual(t, len(crl), maxOfflineCRLSize)
			}
			key, err := ValidateCertificateChainOffline(tc.certs, tc.crls, tc.ts)
			if tc.err != "" {
				assert.EqualError(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			leaf, pErr := x509.ParseCertificate(tc.certs[0])
			require.NoError(t, pErr)
			assert.Equal(t, p256PublicKeyBytes(leaf), key)
		})
	}
	assert.Len(t, readHearthFixture(t, "max-collateral/pck-crl.der"), 32767)
	assert.Len(t, readHearthFixture(t, "max-collateral/root-crl.der"), 32767)
}

// testPrintableName encodes a distinguished name like testDERName, with PrintableString values.
func testPrintableName(attributes ...string) []byte {
	oids := map[string]asn1.ObjectIdentifier{"CN": {2, 5, 4, 3}, "O": {2, 5, 4, 10}}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for i := 0; i+1 < len(attributes); i += 2 {
			b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1ObjectIdentifier(oids[attributes[i]])
					b.AddASN1(cryptobyteasn1.PrintableString, func(b *cryptobyte.Builder) {
						b.AddBytes([]byte(attributes[i+1]))
					})
				})
			})
		}
	})
	return b.BytesOrPanic()
}

// TestJavaX500String checks javaString against X500Principal.toString of JDK 21 (Temurin 21.0.13).
//
//nolint:lll // The vectors are DER names and Java output.
func TestJavaX500String(t *testing.T) {
	for _, tc := range []struct{ der, want string }{
		{"301e311c30090603550405120228e9300f06035504081b0820205c5f402830e9", "SERIALNUMBER=#120228e9 + ST=\"  \\\\_@(0\ufffd\""},
		{"303c313a300d06032a03041e0620ac003d0021301106032a0304140a222020f09f98802022e93016060a2b060104012a020b020114085f29cea3282b28e9", "OID.1.2.3.4=\"\u20ac=!\" + OID.1.2.3.4=\"\\\"  \u00f0\u009f\u0098\u0080 \\\"\u00e9\" + IP=\"_)\u00ce\u00a3(+(\u00e9\""},
		{"302331213010060355042c1c090000005a0011000001300d06035504051e06000a002c0028", "GENERATION=Z\ufffd\ufffd + SERIALNUMBER=\"\n,(\""},
		{"300e310c300a060355040c16035c2c5f", "T=\"\\\\,_\""},
		{"3011310f300d060355040c0c06223a2e3d3b22", "T=\":.=;\""},
		{"303831363010060a0992268993f22c64011913023f22301306092a864886f70d01090102065c2e3e232de9300d060355040502062220cea322e9", "DC=\"?\\\"\" + EMAILADDRESS=#02065c2e3e232de9 + SERIALNUMBER=#02062220cea322e9"},
		{"304931183009060355040c1b02292b300b060355040c02042f3ac3a9312d300c06035504051b053b27285c203009060355042c1202c3a93012060355040a1b0b22c3a90acea3f09f988022", "SERIALNUMBER=\";'(\\\\ \" + GENERATION=#1202c3a9 + O=\"\ufffd\ufffd\n\ufffd\ufffd\ufffd\ufffd\ufffd\ufffd\", T=\")+\" + T=#02042f3ac3a9"},
		{"30173115301306032a03041c0c00000009000003a300000028", "OID.1.2.3.4=\t\u03a3("},
		{"3020310f300d060355042c1306f09f9880233e310d300b06035504051b04222122e9", "SERIALNUMBER=\"\\\"!\\\"\ufffd\", GENERATION=\"\ufffd\ufffd\ufffd\ufffd#>\""},
		{"304d3118300b06032a03040404222c22e93009060355040813020a2f310b3009060355040a1602222931243009060355040a04023ae93009060355040814025f3b300c060355040502052e7f2340e9", "O=#04023ae9 + ST=\"_;\" + SERIALNUMBER=#02052e7f2340e9, O=\"\\\")\", OID.1.2.3.4=#0404222c22e9 + ST=\"\n/\""},
		{"3021311f3013060355040a1c0c0000002200d80100110000013008060355042c16015a", "O=\"\\\"\ufffd\ufffd\" + GENERATION=Z"},
		{"30403112301006092a864886f70d01090112033d61e9310a3008060355040c04012f311e3010060a0992268993f22c6401191e020040300a060355040c0203297f3a", "DC=@ + T=#0203297f3a, T=#04012f, EMAILADDRESS=#12033d61e9"},
		{"30333131300b06035504031204305f2c21300d06032a03041e06002b000900223013060a0992268993f22c6401190c053cc3a92020", "CN=#1204305f2c21 + OID.1.2.3.4=\"+\t\\\"\" + DC=\"<\u00e9  \""},
		{"3034310e300c060355042e1405223a2128223122300f060355040a140822613cc3a9095c22300f06035504030c080027cea32e285a22", "O=\"a<\u00c3\u00a9\t\\\\\" + CN=\"\x00'\u03a3.(Z\\\"\", DNQ=\":!(\""},
		{"301431123010060a0992268993f22c64011904022e2c", "DC=#04022e2c"},
		{"302631243013060a0992268993f22c6401191b0522273c20e9300d06035504030406002ec3a92be9", "DC=\"\\\"'< \ufffd\" + CN=#0406002ec3a92be9"},
		{"304c31143012060a2b060104012a020b020102043fc3a9e93127301706035504031c100000003c000000610000003c0000005a300c06035504050c052c217f7f3d310b300906035504031e020020", "CN=\" \", CN=\"<a<Z\" + SERIALNUMBER=\",!\x7f\x7f=\", IP=#02043fc3a9e9"},
		{"303131163014060a2b060104012a020b02011306c3a9f09f98803117301506092a864886f70d01090104083dc3a9223e2700e9", "EMAILADDRESS=#04083dc3a9223e2700e9, IP=\ufffd\ufffd\ufffd\ufffd\ufffd\ufffd"},
		{"301f311d300c060355042e020527005a3000300d060355040804065a202d2920e9", "DNQ=#020527005a3000 + ST=#04065a202d2920e9"},
		{"3010310e300c0603550403160561230a2020", "CN=\"a#\n  \""},
		{"3030312e3011060a0992268993f22c6401190403093fe9300e0603550403120720203a5cc3a9093009060355040a1b022e09", "DC=#0403093fe9 + CN=#120720203a5cc3a909 + O=.\t"},
		{"3010310e300c06035504031b05f09f9880e9", "CN=\ufffd\ufffd\ufffd\ufffd\ufffd"},
		{"3010310e300c060355042e140522092c4027", "DNQ=\"\\\"\t,@'\""},
		{"30183116301406035504051e0d005f005c002b002b0041dc00d8", "SERIALNUMBER=\"_\\\\++A\ufffd\ufffd\""},
		{"30403113301106092a864886f70d010901040422612ee93110300e060355040304075a7f3b3a5f22e93117301506035504031e0e003f000000220029007f007f0022", "CN=\"?\x00\\\")\x7f\x7f\\\"\", CN=#04075a7f3b3a5f22e9, EMAILADDRESS=#040422612ee9"},
		{"30253114301206032a0304120b202028403ff09f98802020310d300b060355042e1204e282ace9", "DNQ=#1204e282ace9, OID.1.2.3.4=#120b202028403ff09f98802020"},
		{"303b311f300a060355040a0c03205f3d3011060a0992268993f22c6401190c0327293a31183016060a0992268993f22c6401191e080022002300280028", "DC=\"\\\"#((\", O=\" _=\" + DC='):"},
		{"30163114301206032a03040c0b22cea3c3a92729e282ac21", "OID.1.2.3.4=\"\\\"\u03a3\u00e9')\u20ac!\""},
		{"300e310c300a06032a03041303232ee9", "OID.1.2.3.4=\"#.\ufffd\""},
		{"301a3118300a060355040c13032800e9300a060355042e16033009e9", "T=(\x00\ufffd + DNQ=0\t\ufffd"},
	} {
		der, err := hex.DecodeString(tc.der)
		require.NoError(t, err)
		got, err := javaX500String(der)
		require.NoError(t, err)
		assert.Equal(t, tc.want, string(utf16.Decode(got)), tc.der)
	}
}

func TestDecodeJavaStrings(t *testing.T) {
	const r = 0xfffd
	for name, tc := range map[string]struct {
		in   []byte
		want []uint16
	}{
		"pair":                 {[]byte{0xd8, 0x3d, 0xde, 0x00}, []uint16{0xd83d, 0xde00}},
		"high then letter":     {[]byte{0xd8, 0x3d, 0x00, 0x41, 0x00, 0x42}, []uint16{r, 0x42}},
		"lone low":             {[]byte{0xdc, 0x00, 0x00, 0x41}, []uint16{r, 0x41}},
		"high at the end":      {[]byte{0x00, 0x41, 0xd8, 0x3d}, []uint16{0x41, r}},
		"high and odd byte":    {[]byte{0xd8, 0x3d, 0x00}, []uint16{r}},
		"odd byte":             {[]byte{0x00, 0x41, 0x00}, []uint16{0x41, r}},
		"BOM is kept":          {[]byte{0xfe, 0xff, 0x00, 0x41}, []uint16{0xfeff, 0x41}},
		"reversed BOM is kept": {[]byte{0xff, 0xfe}, []uint16{0xfffe}},
	} {
		t.Run("UTF-16BE "+name, func(t *testing.T) { assert.Equal(t, tc.want, decodeJavaUTF16BE(tc.in)) })
	}
	for name, tc := range map[string]struct {
		in   []byte
		want []uint16
	}{
		"BMP":             {[]byte{0, 0, 0, 0x41}, []uint16{0x41}},
		"supplementary":   {[]byte{0, 1, 0xf6, 0}, []uint16{0xd83d, 0xde00}},
		"surrogate value": {[]byte{0, 0, 0xd8, 0x01}, []uint16{0xd801}},
		"above Unicode":   {[]byte{0, 0x11, 0, 0, 0, 0, 0, 0x41}, []uint16{r, 0x41}},
		"leftover":        {[]byte{0, 0, 0, 0x41, 0, 0}, []uint16{0x41, r}},
	} {
		t.Run("UTF-32BE "+name, func(t *testing.T) { assert.Equal(t, tc.want, decodeJavaUTF32BE(tc.in)) })
	}
}

func TestParseX500NameBMPStringSurrogates(t *testing.T) {
	name := func(content ...byte) []byte {
		var b cryptobyte.Builder
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1ObjectIdentifier(asn1.ObjectIdentifier{2, 5, 4, 3})
					b.AddASN1(cryptobyteasn1.Tag(30), func(b *cryptobyte.Builder) { b.AddBytes(content) })
				})
			})
		})
		return b.BytesOrPanic()
	}
	_, err := parseX500Name(name(0x00, 0x41, 0xd8, 0x3d, 0xde, 0x00))
	assert.Error(t, err, "a surrogate pair is illegal in a BMPString")
	_, err = parseX500Name(name(0x00, 0x41, 0xd8, 0x3d, 0x00, 0x42))
	assert.NoError(t, err, "a broken pair decodes to a replacement character")
	s, err := javaX500String(name(0x00, 0x41, 0xdc, 0x00, 0x00))
	require.NoError(t, err)
	assert.Equal(t, "CN=A\ufffd\ufffd", string(utf16.Decode(s)))
	s, err = javaX500String(name(0x00, 0x41, 0xd8, 0x3d))
	require.NoError(t, err)
	assert.Equal(t, utf16.Encode([]rune("CN=A\ufffd")), s, "a high surrogate at the end is replaced")
}

// TestDecodeJavaUTF8 checks decodeJavaUTF8 against new String(bytes, UTF_8) of JDK 21 (Temurin 21.0.13).
func TestDecodeJavaUTF8(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"f8bfefc1", "fffdfffdfffdfffd"},
		{"e1f1f741", "fffdfffdfffd0041"},
		{"009080", "0000fffdfffd"},
		{"41bf", "0041fffd"},
		{"9ff5", "fffdfffd"},
		{"00c2f8bfbf", "0000fffdfffdfffdfffd"},
		{"f1f790e1", "fffdfffdfffdfffd"},
		{"8fe0c2f1", "fffdfffdfffdfffd"},
		{"00e041", "0000fffd0041"},
		{"f1c041", "fffdfffd0041"},
		{"df8f9ff1", "07cffffdfffd"},
		{"ffa0", "fffdfffd"},
		{"c1bf", "fffdfffd"},
		{"f0e0", "fffdfffd"},
		{"ed41f7f4", "fffd0041fffdfffd"},
		{"e0dff5f700", "fffdfffdfffdfffd0000"},
		{"f1f4", "fffdfffd"},
		{"ffff", "fffdfffd"},
		{"f8edffe0", "fffdfffdfffdfffd"},
		{"f5a041f4f8", "fffdfffd0041fffdfffd"},
		{"8fdfede1df", "fffdfffdfffdfffdfffd"},
		{"00f741e19f", "0000fffd0041fffd"},
		{"8ff4", "fffdfffd"},
		{"8090df", "fffdfffdfffd"},
		{"c0c2a0ff80", "fffd00a0fffdfffd"},
		{"c20000", "fffd00000000"},
		{"f0ed", "fffdfffd"},
		{"90f141", "fffdfffd0041"},
		{"90f0c0f0e0", "fffdfffdfffdfffdfffd"},
		{"f7dfbf", "fffd07ff"},
		{"8fc1f8bfc1", "fffdfffdfffdfffdfffd"},
		{"c1f1", "fffdfffd"},
		{"c24190", "fffd0041fffd"},
		{"f1c2e1", "fffdfffdfffd"},
		{"80f7a0f1", "fffdfffdfffdfffd"},
		{"f8f5", "fffdfffd"},
		{"f000f8f5df", "fffd0000fffdfffdfffd"},
		{"9ff8dfbf", "fffdfffd07ff"},
		{"f8c000", "fffdfffd0000"},
		{"e080f1f0", "fffdfffdfffdfffd"},
		{"e282ac", "20ac"},
		{"eda080", "fffd"},
		{"f09f9880", "d83dde00"},
		{"f4908080", "fffdfffdfffdfffd"},
		// A valid second byte followed by a bad third or fourth byte (malformed3 and malformed4 in the JDK).
		{"e28241", "fffd0041"},
		{"e2820041", "fffd00000041"},
		{"f09f4141", "fffd00410041"},
		{"f09f9841", "fffd0041"},
		{"f09f9800", "fffd0000"},
		{"f0908041", "fffd0041"},
		{"f1808041", "fffd0041"},
		{"f4808041", "fffd0041"},
		{"f09f98", "fffd"},
	} {
		in, err := hex.DecodeString(tc.in)
		require.NoError(t, err)
		var sb strings.Builder
		for _, u := range decodeJavaUTF8(in) {
			fmt.Fprintf(&sb, "%04x", u)
		}
		assert.Equal(t, tc.want, sb.String(), tc.in)
	}
}

func TestCertificateIssuerWithInvalidUTF8(t *testing.T) {
	invalid := func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.Tag(4).Constructed().ContextSpecific(), func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
					b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
						b.AddASN1ObjectIdentifier(asn1.ObjectIdentifier{2, 5, 4, 3})
						b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) { b.AddBytes([]byte{0x41, 0xe9}) })
					})
				})
			})
		})
	}
	past := testChainTime().Add(-time.Hour)
	chain := chainSpec{leaf: chainCert{crl: func(crl *testCRL, c, _ *testIssuer) {
		crl.entries = append(crl.entries,
			testCRLEntry{serial: big.NewInt(1), revoked: past,
				extensions: []pkix.Extension{testCertificateIssuer(invalid)}},
			testCRLEntry{serial: c.cert.SerialNumber, revoked: past})
	}}}.build(t)
	_, err := ValidateCertificateChainOffline(chain.certs, chain.crls, testChainTime().UnixMilli())
	require.NoError(t, err, "the CRL parses, and the leaf entry inherits the other issuer")
	s, err := javaX500String([]byte{
		0x30, 0x0d, 0x31, 0x0b, 0x30, 0x09, 0x06, 0x03, 0x55, 0x04, 0x03, 0x0c, 0x02, 0x41, 0xe9,
	})
	require.NoError(t, err)
	assert.Equal(t, "CN=A\ufffd", string(utf16.Decode(s)))
}

// TestAnchorMatchesFirstCertificate checks that the trust anchor is picked by the issuer name of the first
// certificate. The later name chaining check rejects such a chain too, so only this test pins the selection.
func TestAnchorMatchesFirstCertificate(t *testing.T) {
	root := newTestCertificate(t, testCATemplate(1, "Test Root"), newTestKey(t, elliptic.P256()))
	other := newTestCertificate(t, testCATemplate(3, "Other Root"), newTestKey(t, elliptic.P256()))
	leaf := chainCert{}.issue(t, testLeafTemplate(10, "Leaf"), root)
	assert.True(t, anchorMatchesFirstCertificate(root.cert, leaf.cert))
	assert.False(t, anchorMatchesFirstCertificate(other.cert, leaf.cert))
}

// appendAfterTestExtensions inserts data after the extensions sequence inside the [3] element of a certificate
// and after the [3] element in its signed part, which both Java and Go's parser ignore, and signs it again.
func appendAfterTestExtensions(t testing.TB, der, inside, after []byte, key *ecdsa.PrivateKey) []byte {
	extensionsTag := cryptobyteasn1.Tag(3).Constructed().ContextSpecific()
	input := cryptobyte.String(der)
	var cert, tbs cryptobyte.String
	require.True(t, input.ReadASN1(&cert, cryptobyteasn1.SEQUENCE))
	require.True(t, cert.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE))
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for !tbs.Empty() {
			var element, content cryptobyte.String
			var tag cryptobyteasn1.Tag
			require.True(t, tbs.ReadAnyASN1Element(&element, &tag))
			if tag != extensionsTag {
				b.AddBytes(element)
				continue
			}
			require.True(t, element.ReadASN1(&content, extensionsTag))
			b.AddASN1(extensionsTag, func(b *cryptobyte.Builder) {
				b.AddBytes(content)
				b.AddBytes(inside)
			})
		}
		b.AddBytes(after)
	})
	return signTestTBS(t, b.BytesOrPanic(), testOIDECDSAWithSHA256(), crypto.SHA256, key)
}

// TestCriticalExtensionsGoRefuses checks certificates with a critical authority key identifier, subject key
// identifier or authority information access extension. Go's x509 parser rejects them ("incorrectly marked
// critical"); Java reads them as non-critical ones, does not check the critical extensions of the trust anchor,
// and rejects a certificate in the path for them as unrecognized critical extensions. Java and Go's parser
// ignore data after the extensions sequence inside the [3] element and after the [3] element, so such data does
// not change the results.
func TestCriticalExtensionsGoRefuses(t *testing.T) {
	keyID := bytes.Repeat([]byte{7}, 20)
	var ski, aia cryptobyte.Builder
	ski.AddASN1OctetString(keyID)
	aia.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1ObjectIdentifier(asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 48, 2})
			b.AddASN1(cryptobyteasn1.Tag(6).ContextSpecific(), func(b *cryptobyte.Builder) {
				b.AddBytes([]byte("http://ca.example.com/root.der"))
			})
		})
	})
	rootKey := newTestKey(t, elliptic.P256())
	rootTmpl := testCATemplate(1, "Test Root")
	rootTmpl.SubjectKeyId = keyID
	rootTmpl.ExtraExtensions = []pkix.Extension{
		testExtension(oidExtensionSubjectKeyID(), true, ski.BytesOrPanic()),
		testExtension(oidExtensionAuthorityInfoAccess(), true, aia.BytesOrPanic()),
	}
	plainRootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, rootKey.Public(), rootKey)
	require.NoError(t, err)
	_, err = x509.ParseCertificate(plainRootDER)
	require.ErrorContains(t, err, "incorrectly marked critical")
	plainRootCert, err := ParseDERCertificate(plainRootDER)
	require.NoError(t, err)

	leafKey := newTestKey(t, elliptic.P256())
	leafTmpl := testLeafTemplate(100, "Test Leaf")
	leafTmpl.ExtraExtensions = []pkix.Extension{testAuthorityKeyID(func(b *cryptobyte.Builder) {
		addTestKeyID(b, keyID)
	})}
	leafTmpl.ExtraExtensions[0].Critical = true
	plainLeafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, plainRootCert, leafKey.Public(), rootKey)
	require.NoError(t, err)

	null := []byte{0x05, 0x00}
	for _, tc := range []struct {
		name          string
		inside, after []byte
	}{
		{name: "plain"},
		{name: "data after the extensions sequence", inside: null},
		{name: "data after the extensions", after: null},
		{name: "data in both places", inside: null, after: null},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootDER, leafDER := plainRootDER, plainLeafDER
			if tc.inside != nil || tc.after != nil {
				rootDER = appendAfterTestExtensions(t, plainRootDER, tc.inside, tc.after, rootKey)
				leafDER = appendAfterTestExtensions(t, plainLeafDER, tc.inside, tc.after, rootKey)
			}
			rootCert, pErr := ParseDERCertificate(rootDER)
			require.NoError(t, pErr)
			assert.Equal(t, rootDER, rootCert.Raw)
			assert.Equal(t, keyID, rootCert.SubjectKeyId)
			for _, id := range []asn1.ObjectIdentifier{oidExtensionSubjectKeyID(), oidExtensionAuthorityInfoAccess()} {
				i := slices.IndexFunc(rootCert.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(id) })
				require.GreaterOrEqual(t, i, 0, id.String())
				assert.True(t, rootCert.Extensions[i].Critical, id.String())
			}
			root := &testIssuer{key: rootKey, cert: rootCert, der: rootDER}
			crl := defaultTestCRL(root).sign(t, rootKey)
			ts := testChainTime().UnixMilli()

			t.Run("CRL issuer", func(t *testing.T) {
				_, cErr := ValidateCRL(crl, rootDER, ts)
				assert.NoError(t, cErr)
			})
			t.Run("one certificate", func(t *testing.T) {
				_, cErr := ValidateCertificateChainOffline([][]byte{rootDER}, nil, ts)
				assert.NoError(t, cErr)
			})
			t.Run("trust anchor", func(t *testing.T) {
				leaf := chainCert{}.issue(t, testLeafTemplate(100, "Test Leaf"), root)
				_, cErr := ValidateCertificateChainOffline([][]byte{leaf.der, rootDER}, [][]byte{crl}, ts)
				assert.NoError(t, cErr)
			})
			t.Run("certificate in the path", func(t *testing.T) {
				leafCert, cErr := ParseDERCertificate(leafDER)
				require.NoError(t, cErr)
				assert.Equal(t, leafDER, leafCert.Raw)
				_, cErr = ValidateCertificateChainOffline([][]byte{leafDER, rootDER}, [][]byte{crl}, ts)
				assert.ErrorContains(t, cErr, "unrecognized critical extension(s)")
			})
		})
	}
}

// testNestedOctetString returns an OCTET STRING aa wrapped in constructed OCTET STRINGs, depth levels in all.
func testNestedOctetString(depth int) string {
	v := []byte{0x04, 0x01, 0xaa}
	for range depth - 1 {
		v = append([]byte{0x24, byte(len(v))}, v...)
	}
	return hex.EncodeToString(v)
}

// TestKeyIDsParsedLikeJava checks the authority and subject key identifier values against Java's
// AuthorityKeyIdentifierExtension and SubjectKeyIdentifierExtension (java: their answers, measured on Temurin
// 21.0.13 together with 13.5k random mutations of these values, all with the same results). Java rejects a
// certificate with a critical one that does not parse, and a CRL with any one that does not parse. Go's parser
// reads these values only loosely in a certificate once their critical flag is cleared, and not at all in a CRL.
func TestKeyIDsParsedLikeJava(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ski   bool // A subject key identifier, else an authority key identifier.
		value string
		java  bool
		// goRejects marks the BER forms that Go's parser rejects in a certificate whatever their criticality
		// (see "BER inside the signed part" in the plan's Known limits of parity); a CRL is not affected.
		goRejects bool
	}{
		{name: "SKI", ski: true, value: "0401aa", java: true},
		{name: "SKI empty", ski: true, value: "0400", java: true},
		{name: "SKI data after", ski: true, value: "0401aa00"},
		{name: "SKI NULL", ski: true, value: "0500"},
		{name: "SKI primitive application tag 4", ski: true, value: "4401aa"},
		{name: "SKI constructed", ski: true, value: "24030401aa", java: true, goRejects: true},
		{name: "SKI constructed empty", ski: true, value: "2400", java: true, goRejects: true},
		{name: "SKI constructed application tag 4", ski: true, value: "64030401aa", java: true, goRejects: true},
		{name: "SKI constructed with an INTEGER", ski: true, value: "2403020101", goRejects: true},
		{name: "SKI long length", ski: true, value: "048101aa", java: true, goRejects: true},
		{name: "SKI nested 30 levels", ski: true, value: testNestedOctetString(30), java: true, goRejects: true},
		{name: "SKI nested 31 levels", ski: true, value: testNestedOctetString(31), goRejects: true},
		{name: "AKI empty", value: "3000", java: true},
		{name: "AKI key ID", value: "30038001aa", java: true},
		{name: "AKI serial", value: "3003820101", java: true},
		{name: "AKI NULL", value: "30020500"},
		{name: "AKI data after", value: "30000500"},
		{name: "AKI key ID twice", value: "30068001aa8001bb"},
		{name: "AKI constructed key ID", value: "3003a001aa"},
		{name: "AKI SET", value: "31038001aa"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := hex.DecodeString(tc.value)
			require.NoError(t, err)
			id := oidExtensionAuthorityKeyID()
			if tc.ski {
				id = oidExtensionSubjectKeyID()
			}
			key := newTestKey(t, elliptic.P256())
			tmpl := testCATemplate(1, "Test Root")
			tmpl.ExtraExtensions = []pkix.Extension{testExtension(id, true, value)}
			der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
			require.NoError(t, err)
			_, err = ParseDERCertificate(der)
			if tc.java && !tc.goRejects {
				require.NoError(t, err)
				_, err = ValidateCertificateChainOffline([][]byte{der}, nil, testChainTime().UnixMilli())
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}

			issuerTmpl := testCATemplate(1, "Test Root")
			issuerDER, err := x509.CreateCertificate(rand.Reader, issuerTmpl, issuerTmpl, key.Public(), key)
			require.NoError(t, err)
			issuerCert, err := ParseDERCertificate(issuerDER)
			require.NoError(t, err)
			crl := defaultTestCRL(&testIssuer{key: key, cert: issuerCert, der: issuerDER})
			crl.extensions = append(crl.extensions, testExtension(id, false, value))
			_, err = ValidateCRL(crl.sign(t, key), issuerDER, testChainTime().UnixMilli())
			switch {
			case tc.java:
				assert.NoError(t, err)
			case tc.ski: // Go's CRL parser does not read a subject key identifier.
				assert.ErrorContains(t, err, "invalid extension "+id.String())
			default:
				assert.Error(t, err)
			}
		})
	}
}

// TestJavaOIDString compares the dotted form with a plain base 128 decoder on arcs of all sizes.
func TestJavaOIDString(t *testing.T) {
	arc := func(content []byte) *big.Int {
		r := new(big.Int)
		for _, b := range content {
			r.Mul(r, big.NewInt(128)).Add(r, big.NewInt(int64(b&0x7f)))
		}
		return r
	}
	encoded := func(size int, first byte) []byte { // An arc of the given size with different payload bits.
		r := make([]byte, size)
		for i := range r {
			r[i] = 0x80 | byte(i*37+11)
		}
		r[0] = 0x80 | first
		r[size-1] &= 0x7f
		return r
	}
	for _, size := range []int{1, 2, 3, 7, 8, 9, 10, 15, 16, 17, 100, 4095} {
		for _, first := range []byte{0x01, 0x40, 0x7f} {
			a := encoded(size, first)
			got, ok := javaOIDString(append([]byte{0x2a}, a...))
			require.True(t, ok)
			assert.Equal(t, "1.2."+arc(a).String(), got, "size %d", size)
		}
		if size > 1 { // The first subidentifier holds two arcs.
			a := encoded(size, 0x7f)
			got, ok := javaOIDString(a)
			require.True(t, ok)
			assert.Equal(t, "2."+new(big.Int).Sub(arc(a), big.NewInt(80)).String(), got, "size %d", size)
		}
	}
	for _, tc := range []struct {
		enc  []byte
		want string
	}{
		{[]byte{0x00}, "0.0"}, {[]byte{0x27}, "0.39"}, {[]byte{0x28}, "1.0"}, {[]byte{0x4f}, "1.39"},
		{[]byte{0x50}, "2.0"}, {[]byte{0x7f}, "2.47"}, {[]byte{0x2a, 0x00, 0x7f}, "1.2.0.127"},
	} {
		got, ok := javaOIDString(tc.enc)
		require.True(t, ok)
		assert.Equal(t, tc.want, got)
	}
	for _, enc := range [][]byte{
		nil, {0x80}, {0x80, 0x01}, {0x2a, 0x80, 0x01}, {0x2a, 0x81}, append([]byte{0x2a}, encoded(4096, 1)...),
	} {
		_, ok := javaOIDString(enc)
		assert.False(t, ok, "%x", enc)
	}
}

// TestRevokedCertificateEntryPrintsIssuerOnce checks that the name of the issuer is not printed again for every entry
// of a CRL that inherits it. Otherwise, a small CRL with a long name and many entries takes seconds.
func TestRevokedCertificateEntryPrintsIssuerOnce(t *testing.T) {
	name := testDERName("CN", "Test CA")
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), RawIssuer: name}
	allocations := func(entries int) float64 {
		rl := &x509.RevocationList{RawIssuer: name}
		for range entries {
			rl.RevokedCertificateEntries = append(rl.RevokedCertificateEntries,
				x509.RevocationListEntry{SerialNumber: big.NewInt(1)})
		}
		return testing.AllocsPerRun(10, func() {
			entry, err := revokedCertificateEntry(rl, cert)
			require.NoError(t, err)
			require.Same(t, &rl.RevokedCertificateEntries[entries-1], entry)
		})
	}
	assert.InDelta(t, allocations(1), allocations(1000), 2)
}
