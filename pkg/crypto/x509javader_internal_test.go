package crypto

import (
	"bytes"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// The expected results of the tests below are what JDK 21 (Temurin 21.0.13) gives for the same bytes with
// sun.security.x509.BasicConstraintsExtension, CertificatePoliciesExtension and PolicyMappingsExtension.

func TestParseJavaBasicConstraintsFirstElement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		ok    bool
	}{
		{"truncated element", "300130", false},
		{"truncated element of one byte", "300102", false},
		{"empty sequence first", "30023000", true},
		{"non-minimal length", "3003308100", true},
		{"four length bytes", "3006308400000000", true},
		{"five length bytes", "300730850000000000", false},
		{"length beyond int", "3006308480000000", false},
		{"length beyond content", "3003308101", false},
		{"indefinite constructed", "300430800000", true},
		{"indefinite context-specific constructed", "3004a0800000", true},
		{"indefinite primitive", "300404800000", false},
		{"high tag number", "30031f0100", false},
		{"octet string", "30020400", true},
		{"integer", "3003020105", true},
		{"element followed by garbage", "300430000101", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := hex.DecodeString(tc.value)
			require.NoError(t, err)
			got, ok := parseJavaBasicConstraints(value)
			assert.Equal(t, tc.ok, ok)
			if ok {
				assert.Equal(t, -1, got)
			}
		})
	}
}

func TestReadJavaOID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    string // Empty for an error.
	}{
		{"short", "2a03", "1.2.3"},
		{"arc of 2^32", "2a039080808000", "1.2.3.4294967296"},
		{"arc beyond 2^64", "2a03ffffffffffffffffffff7f", "1.2.3.151115727451828646838271"},
		{"first subidentifier of 2^32", "9080808000", "2.4294967216"},
		{"first subidentifier of two bytes", "8f7f", "2.1967"},
		{"first subidentifier 0", "00", "0.0"},
		{"first subidentifier 39", "27", "0.39"},
		{"first subidentifier 40", "28", "1.0"},
		{"first subidentifier 79", "4f", "1.39"},
		{"first subidentifier 80", "50", "2.0"},
		{"first subidentifier 127", "7f", "2.47"},
		{"anyPolicy", "551d2000", anyPolicyOID},
		{"empty", "", ""},
		{"leading 0x80", "2a8003", ""},
		{"leading 0x80 in the first subidentifier", "8001", ""},
		{"not ended", "2a83", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, err := hex.DecodeString(tc.content)
			require.NoError(t, err)
			got, ok := readJavaOID(testOIDElement(content))
			assert.Equal(t, tc.want != "", ok)
			assert.Equal(t, tc.want, got)
		})
	}
	t.Run("size limit", func(t *testing.T) {
		long := func(n int) []byte { // 1.2. followed by one arc encoded in n-1 bytes.
			return append(append([]byte{0x2a}, bytes.Repeat([]byte{0x81}, n-2)...), 0x01)
		}
		_, ok := readJavaOID(testOIDElement(long(4096)))
		assert.True(t, ok)
		_, ok = readJavaOID(testOIDElement(long(4097)))
		assert.False(t, ok)
	})
	t.Run("other tag", func(t *testing.T) {
		s := cryptobyte.String{0x04, 0x01, 0x2a}
		_, ok := readJavaOID(&s)
		assert.False(t, ok)
	})
}

func testOIDElement(content []byte) *cryptobyte.String {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.OBJECT_IDENTIFIER, func(b *cryptobyte.Builder) { b.AddBytes(content) })
	s := cryptobyte.String(b.BytesOrPanic())
	return &s
}

func TestParseJavaPolicyExtensionsLargeArcs(t *testing.T) {
	policies, err := hex.DecodeString("300b300906072a039080808000")
	require.NoError(t, err)
	p, ok := parseJavaCertificatePolicies(policies)
	require.True(t, ok)
	assert.Equal(t, []javaPolicyInformation{{oid: "1.2.3.4294967296"}}, p)

	mappings, err := hex.DecodeString("300f300d06072a03908080800006022a04")
	require.NoError(t, err)
	m, ok := parseJavaPolicyMappings(mappings)
	require.True(t, ok)
	assert.Equal(t, []javaPolicyMapping{{issuerDomain: "1.2.3.4294967296", subjectDomain: "1.2.4"}}, m)

	badQualifier, err := hex.DecodeString("300d300b06022a033005300306012a")
	require.NoError(t, err)
	_, ok = parseJavaCertificatePolicies(badQualifier)
	assert.True(t, ok, "qualifier with a valid identifier")
	badQualifier[len(badQualifier)-1] = 0x80 // The qualifier identifier is not ended.
	_, ok = parseJavaCertificatePolicies(badQualifier)
	assert.False(t, ok, "qualifier with an identifier that is not ended")
}

func TestParseDERCertificateCriticalPolicyWithLargeArc(t *testing.T) {
	for name, tc := range map[string]struct {
		id    asn1.ObjectIdentifier
		value string
		ok    bool
	}{
		"policy arc of 2^32":  {oidExtensionCertificatePolicies(), "300b300906072a039080808000", true},
		"policy leading 0x80": {oidExtensionCertificatePolicies(), "3007300506032a8003", false},
		"mapping arc of 2^32": {oidExtensionPolicyMappings(), "300f300d06072a03908080800006022a04", true},
	} {
		t.Run(name, func(t *testing.T) {
			value, err := hex.DecodeString(tc.value)
			require.NoError(t, err)
			tmpl := testCATemplate(1, "Test CA")
			tmpl.ExtraExtensions = append(tmpl.ExtraExtensions, testExtension(tc.id, true, value))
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

func TestValidateCRLCertificateIssuerWithLargeArc(t *testing.T) {
	issuer := newTestCertificate(t, testCATemplate(1, "Test CA"), newTestKey(t, elliptic.P256()))
	name := func(oid []byte) []byte {
		var b cryptobyte.Builder
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
				b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1(cryptobyteasn1.OBJECT_IDENTIFIER, func(b *cryptobyte.Builder) { b.AddBytes(oid) })
					b.AddASN1(cryptobyteasn1.UTF8String, func(b *cryptobyte.Builder) { b.AddBytes([]byte("x")) })
				})
			})
		})
		return b.BytesOrPanic()
	}
	for desc, tc := range map[string]struct {
		oid []byte
		ok  bool
	}{
		"arc of 2^32":  {[]byte{0x2a, 0x03, 0x90, 0x80, 0x80, 0x80, 0x00}, true},
		"leading 0x80": {[]byte{0x2a, 0x80, 0x03}, false},
	} {
		t.Run(desc, func(t *testing.T) {
			crl := defaultTestCRL(issuer)
			crl.entries = []testCRLEntry{{serial: big.NewInt(5), revoked: testChainTime(),
				extensions: []pkix.Extension{testCertificateIssuer(addTestDirectoryName(name(tc.oid)))}}}
			_, err := ValidateCRL(crl.sign(t, issuer.key), issuer.der, testChainTime().UnixMilli())
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// FuzzReadJavaOID checks readJavaOID against cryptobyte on the identifiers that cryptobyte reads, those with
// arcs below 2^31.
func FuzzReadJavaOID(f *testing.F) {
	f.Add([]byte{0x2a, 0x03})
	f.Add([]byte{0x55, 0x1d, 0x20, 0x00})
	f.Add([]byte{0x2a, 0x03, 0x90, 0x80, 0x80, 0x80, 0x00})
	f.Fuzz(func(t *testing.T, content []byte) {
		got, ok := readJavaOID(testOIDElement(content))
		var oid asn1.ObjectIdentifier
		if testOIDElement(content).ReadASN1ObjectIdentifier(&oid) {
			if !ok || got != oid.String() {
				t.Fatalf("%x: got %q, %v; cryptobyte gives %q", content, got, ok, oid)
			}
		}
	})
}

// TestJavaBERExtensionFields checks the fields that Go's x509 parser does not read, so that BER encodings of them
// reach Gowaves. The expected results are what JDK 21 (Temurin 21.0.13) gives with
// AuthorityKeyIdentifierExtension, CertificatePoliciesExtension, BasicConstraintsExtension and
// PolicyConstraintsExtension: the key identifier and serial number, the policies with a flag for qualifiers,
// getBasicConstraints, and the require and inhibit fields. The same comparison passed on 90,000 random encodings
// of the first three and 53,000 of the policy constraints.
func TestJavaBERExtensionFields(t *testing.T) {
	for _, tc := range []struct {
		kind, name, value, want string
	}{
		{"aki", "serial with a redundant 0x00", "3009800301020382020005", "ok 010203 5"},
		{"aki", "serial with a redundant 0xff", "300980030102038202ff85", "ok 010203 -123"},
		{"aki", "serial before key identifier, long form lengths", "300d82810105808400000003010203", "ok 010203 5"},
		{"aki", "empty serial", "30058200800101", "err"},
		{"aki", "serial, then key identifier with five length bytes", "300b8201058085000000000101", "err"},
		{"aki", "serial, then key identifier with an indefinite length", "300a82010580800401010000", "err"},
		{"aki", "serial, then constructed key identifier", "3008820105a003040101", "err"},
		{"aki", "serial, then high tag number", "30068201059f0101", "err"},
		{"aki", "serial, then a duplicate serial", "300782010582810106", "err"},
		{"aki", "serial, then a truncated key identifier", "300782010580810501", "err"},
		{"pol", "qualifiers with a long form length", "3012301006022a03308109300706012a16026162", "ok 1.2.3:1"},
		{"pol", "qualifier with a long form length", "3013301106022a03300b3082000706012a16026162", "ok 1.2.3:1"},
		{"pol", "qualifier identifier with a long form length", "300e300c06022a03300630040681012a", "ok 1.2.3:1"},
		{"pol", "indefinite qualifiers", "3013301106022a033080300706012a160261620000", "ok 1.2.3:1"},
		{"pol", "indefinite qualifiers and qualifier", "3011300f06022a033080308006012a00000000", "ok 1.2.3:1"},
		{"pol", "indefinite qualifiers without end-of-contents", "3011300f06022a033080300706012a16026162", "err"},
		{"pol", "indefinite qualifiers with a long form length inside", "3010300e06022a03308030810306012a0000",
			"err"},
		{"pol", "indefinite qualifiers with an indefinite primitive inside",
			"3014301206022a033080308006800500000000000000", "ok 1.2.3:1"},
		{"pol", "empty indefinite qualifiers", "300a300806022a0330800000", "err"},
		{"pol", "indefinite primitive qualifiers", "3013301106022a030480300706012a160261620000", "err"},
		{"pol", "qualifier without identifier", "300e300c06022a033006300416026162", "err"},
		{"pol", "indefinite qualifiers over 127 bytes",
			"3081aa3081a706022a033080" + "30819c06012a168196" + strings.Repeat("61", 150) + "0000", "ok 1.2.3:1"},
		{"pol", "indefinite qualifiers and qualifier over 255 bytes",
			"3082011b3082011706022a0330803080" + "06012a16820104" + strings.Repeat("61", 260) + "00000000",
			"ok 1.2.3:1"},
		{"bc", "indefinite first element", "300430800000", "ok -1"},
		{"bc", "indefinite first element without end-of-contents", "30023080", "err"},
		{"bc", "indefinite first element with a long form length inside", "30083080048101610000", "ok -1"},
		{"bc", "indefinite first element with a nested indefinite element", "300b3080a08004016100000000", "ok -1"},
		{"bc", "indefinite first element with an element over its end", "30083080040500000000", "err"},
		{"pc", "inhibit, then require with a redundant 0x00", "300781010580020000", "ok 0 5"},
		{"pc", "require -1 with a redundant 0xff, then inhibit", "30078002ffff810100", "ok -1 0"},
		{"pc", "require -1, then a duplicate require", "30068001ff800102", "ok 2 -1"},
		{"pc", "inhibit -1, then a duplicate inhibit", "30068101ff810100", "ok -1 0"},
		{"pc", "duplicate require", "3006800101800102", "err"},
		{"pc", "duplicate inhibit", "3006810101810102", "err"},
		{"pc", "long form lengths", "300780810101810105", "ok 1 5"},
		{"pc", "four length bytes", "300a818400000001078001ff", "ok -1 7"},
		{"pc", "five length bytes", "30088085000000000101", "err"},
		{"pc", "int max with a redundant 0x00", "30078005007fffffff", "ok 2147483647 -1"},
		{"pc", "int min with a redundant 0xff", "30078005ff80000000", "ok -2147483648 -1"},
		{"pc", "above int max", "3007800500ffffffff", "err"},
		{"pc", "below int min", "30078005ff7fffffff", "err"},
		{"pc", "empty integer", "30028000", "err"},
		{"pc", "unknown tag", "3003830100", "err"},
		{"pc", "constructed require", "3003a00100", "err"},
		{"pc", "constructed require after a DER one", "3008a0030201ff80020005", "err"},
		{"pc", "garbage after the fields", "3006800101810102ff", "err"},
		{"pc", "indefinite sequence", "30808001018101020000", "ok 1 2"},
	} {
		t.Run(tc.kind+" "+tc.name, func(t *testing.T) {
			value, err := hex.DecodeString(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, javaBERFieldsResult(tc.kind, value))
		})
	}
}

func javaAuthorityKeyIDResult(value []byte) string {
	cert := &x509.Certificate{Extensions: []pkix.Extension{{Id: oidExtensionAuthorityKeyID(), Value: value}}}
	r, ok := parseJavaAuthorityKeyID(cert)
	if !ok {
		return "err"
	}
	id, serial := "-", "-"
	if r.keyID != nil {
		s := cryptobyte.String(r.keyID)
		var content cryptobyte.String
		if !s.ReadASN1(&content, cryptobyteasn1.OCTET_STRING) {
			return "bad key identifier"
		}
		id = hex.EncodeToString(content)
	}
	if r.serial != nil {
		serial = r.serial.String()
	}
	return "ok " + id + " " + serial
}

func javaBERFieldsResult(kind string, value []byte) string {
	switch kind {
	case "aki":
		return javaAuthorityKeyIDResult(value)
	case "pol":
		p, ok := parseJavaCertificatePolicies(value)
		if !ok {
			return "err"
		}
		r := "ok"
		for _, info := range p {
			q := "0"
			if info.hasQualifiers {
				q = "1"
			}
			r += " " + info.oid + ":" + q
		}
		return r
	case "pc":
		require, inhibit, ok := parseJavaPolicyConstraints(value)
		if !ok {
			return "err"
		}
		return fmt.Sprintf("ok %d %d", require, inhibit)
	default:
		bc, ok := parseJavaBasicConstraints(value)
		if !ok {
			return "err"
		}
		return "ok " + big.NewInt(int64(bc)).String()
	}
}

func TestJavaConvertIndefinite(t *testing.T) {
	// The expected results are what JDK 21 (Temurin 21.0.13) DerIndefLenConverter.convertBytes gives.
	a := func(n int) string { return strings.Repeat("61", n) }
	for _, tc := range []struct {
		name, data, want string
	}{
		{"empty", "30800000", "3000"},
		{"bytes after the element are kept", "308000000102", "30000102"},
		{"nested", "3080a080040161000000000505", "3005a0030401610505"},
		// The non-minimal length is rewritten in one byte, but the section length counts two: Java leaves a zero.
		{"non-minimal length inside", "30800481016100000a", "3004040161000a"},
		{"content over 127 bytes", "30800481c5" + a(197) + "0000", "3081c80481c5" + a(197)},
		{"nested, content over 127 bytes", "3080a0800481c8" + a(200) + "00000000", "3081cea081cb0481c8" + a(200)},
		{"content over 255 bytes", "30800482012c" + a(300) + "0000", "308201300482012c" + a(300)},
		{
			"short nested section in a long element",
			"3080a080047d" + a(125) + "0000047f" + a(127) + "0000",
			"30820102a07f047d" + a(125) + "047f" + a(127),
		},
		{
			"long nested section in a long element",
			"3080a08004820100" + a(256) + "00000481c8" + a(200) + "0000",
			"308201d3a082010404820100" + a(256) + "0481c8" + a(200),
		},
		{"bytes after a long element are kept", "30800481c8" + a(200) + "00000102", "3081cb0481c8" + a(200) + "0102"},
		// The two-byte length is rewritten in one byte, but the section length counts two: Java leaves a zero.
		{"non-minimal long form length inside", "3080048200c8" + a(200) + "0000", "3081cc0481c8" + a(200) + "00"},
		{"truncated long form length inside", "3080048201000000", ""},
		{"five length bytes inside", "308004850000000001610000", ""},
		{"no end-of-contents", "3080040161", ""},
		{"element over the end", "308004050000", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := hex.DecodeString(tc.data)
			require.NoError(t, err)
			got, size, ok := javaConvertIndefinite(data)
			assert.Equal(t, tc.want != "", ok)
			if ok { // Java keeps the bytes after the element, Gowaves leaves them in the input.
				got = append(got, data[size:]...)
			}
			assert.Equal(t, tc.want, hex.EncodeToString(got))
		})
	}
}

// FuzzReadJavaBERElement checks that readJavaBERElement never panics and only consumes input.
func FuzzReadJavaBERElement(f *testing.F) {
	f.Add([]byte{0x30, 0x80, 0x04, 0x81, 0x01, 0x61, 0x00, 0x00})
	f.Add([]byte{0x30, 0x80, 0xa0, 0x80, 0x04, 0x01, 0x61, 0x00, 0x00, 0x00, 0x00, 0x05})
	f.Add([]byte{0x30, 0x84, 0x00, 0x00, 0x00, 0x01, 0x05})
	f.Fuzz(func(t *testing.T, data []byte) {
		s := cryptobyte.String(data)
		if _, _, ok := readJavaBERElement(&s); ok && len(s) >= len(data) {
			t.Fatalf("%x: nothing consumed", data)
		}
	})
}

// TestJavaBERExtensionValues checks the extensions that a CRL can hold with values in BER, which Go's x509 parser
// does not check there. The expected results are what JDK 21 (Temurin 21.0.13) gives with
// BasicConstraintsExtension (getBasicConstraints), InhibitAnyPolicyExtension (skipCerts) and
// PolicyMappingsExtension for the same bytes; "error" means that the constructor throws.
func TestJavaBERExtensionValues(t *testing.T) {
	basicConstraints := func(v []byte) string {
		r, ok := parseJavaBasicConstraints(v)
		if !ok {
			return "error"
		}
		return fmt.Sprint(r)
	}
	inhibitAnyPolicy := func(v []byte) string {
		r, ok := parseJavaInhibitAnyPolicy(v)
		if !ok {
			return "error"
		}
		return fmt.Sprint(r)
	}
	policyMappings := func(v []byte) string {
		r, ok := parseJavaPolicyMappings(v)
		if !ok {
			return "error"
		}
		var sb strings.Builder
		for _, m := range r {
			fmt.Fprintf(&sb, "%s>%s;", m.issuerDomain, m.subjectDomain)
		}
		return sb.String()
	}
	for _, tc := range []struct {
		name  string
		parse func([]byte) string
		value string
		want  string
	}{
		{"BC cA 0x01", basicConstraints, "3003010101", "2147483647"},
		{"BC cA 0xff", basicConstraints, "30030101ff", "2147483647"},
		{"BC cA 0x00", basicConstraints, "3003010100", "-1"},
		{"BC BOOLEAN of two bytes", basicConstraints, "30040102ffff", "error"},
		{"BC empty BOOLEAN", basicConstraints, "30020100", "error"},
		{"BC long-form sequence length", basicConstraints, "3081030101ff", "2147483647"},
		{"BC path length", basicConstraints, "30060101ff020105", "5"},
		{"BC path length with a redundant zero", basicConstraints, "30070101ff02020005", "5"},
		{"BC path length with a redundant 0xff", basicConstraints, "30070101ff0202ffff", "-1"},
		{"BC long-form path length", basicConstraints, "30070101ff02810105", "5"},
		{"BC path length not an INTEGER", basicConstraints, "30060101ff040105", "error"},
		{"BC indefinite sequence", basicConstraints, "30800101ff0201030000", "3"},
		{"BC path length beyond int", basicConstraints, "300a0101ff02050080000000", "error"},
		{"BC element after the path length", basicConstraints, "30080101ff0201050500", "5"},
		{"BC empty path length", basicConstraints, "30050101ff0200", "error"},
		{"BC data after the sequence", basicConstraints, "3005010101020100", "error"},
		{"BC not cA with a path length", basicConstraints, "3006010100020105", "-1"},
		{"IAP zero", inhibitAnyPolicy, "020100", "0"},
		{"IAP redundant zero", inhibitAnyPolicy, "02020001", "1"},
		{"IAP long-form length", inhibitAnyPolicy, "02810101", "1"},
		{"IAP -1", inhibitAnyPolicy, "0201ff", "2147483647"},
		{"IAP -1 with a redundant 0xff", inhibitAnyPolicy, "0202ffff", "2147483647"},
		{"IAP -2", inhibitAnyPolicy, "0201fe", "error"},
		{"IAP empty", inhibitAnyPolicy, "0200", "error"},
		{"IAP not an INTEGER", inhibitAnyPolicy, "040101", "error"},
		{"IAP trailing data", inhibitAnyPolicy, "02010100", "error"},
		{"IAP beyond int", inhibitAnyPolicy, "02050080000000", "error"},
		{"PM DER", policyMappings, "300a300806022a0306022a04", "1.2.3>1.2.4;"},
		{"PM long-form sequence length", policyMappings, "30810a300806022a0306022a04", "1.2.3>1.2.4;"},
		{"PM long-form OID length", policyMappings, "300b30090681022a0306022a04", "1.2.3>1.2.4;"},
		{"PM indefinite lengths", policyMappings, "3080308006022a0306022a0400000000", "1.2.3>1.2.4;"},
		{"PM element after the domains", policyMappings, "300c300a06022a0306022a040500", "1.2.3>1.2.4;"},
		{"PM no subject domain", policyMappings, "3006300406022a03", "error"},
		{"PM empty", policyMappings, "3000", ""},
		{"PM mapping not a SEQUENCE", policyMappings, "300a310806022a0306022a04", "error"},
		{"PM subject domain not an OID", policyMappings, "300a300806022a0304022a04", "error"},
		{"PM trailing data", policyMappings, "300a300806022a0306022a0400", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := hex.DecodeString(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, tc.parse(value))
		})
	}
}
