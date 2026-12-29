package crypto

import (
	"encoding/asn1"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// Code points are written as numbers so that no tool can turn an escape into a different character.
func cps(r ...rune) string { return string(r) }

type testAVA struct {
	oid   asn1.ObjectIdentifier
	tag   cryptobyteasn1.Tag
	value string
}

const (
	tagUTF8      = cryptobyteasn1.UTF8String
	tagPrintable = cryptobyteasn1.Tag(asn1.TagPrintableString)
	tagIA5       = cryptobyteasn1.Tag(asn1.TagIA5String)
)

func testOIDCN() asn1.ObjectIdentifier      { return asn1.ObjectIdentifier{2, 5, 4, 3} }
func testOIDO() asn1.ObjectIdentifier       { return asn1.ObjectIdentifier{2, 5, 4, 10} }
func testOIDSurname() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 4, 4} }
func testOIDOU() asn1.ObjectIdentifier      { return asn1.ObjectIdentifier{2, 5, 4, 11} }
func testOIDStreet() asn1.ObjectIdentifier  { return asn1.ObjectIdentifier{2, 5, 4, 9} }
func testOIDUID() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 1}
}
func testOIDLargeArc() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{1, 2, 3, 1 << 32} }
func testOIDDC() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 25}
}

func encodeTestName(rdns ...[]testAVA) []byte {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		for _, rdn := range rdns {
			b.AddASN1(cryptobyteasn1.SET, func(b *cryptobyte.Builder) {
				for _, a := range rdn {
					b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
						b.AddASN1ObjectIdentifier(a.oid)
						b.AddASN1(a.tag, func(b *cryptobyte.Builder) { b.AddBytes([]byte(a.value)) })
					})
				}
			})
		}
	})
	return b.BytesOrPanic()
}

func cnName(tag cryptobyteasn1.Tag, value string) []byte {
	return encodeTestName([]testAVA{{testOIDCN(), tag, value}})
}

func utf8CN(value string) []byte { return cnName(tagUTF8, value) }

// TestEqualX500Names checks name equality as Java's X500Principal.equals decides it. Every pair was compared
// with JDK 21.
func TestEqualX500Names(t *testing.T) {
	sigma := cps(0x3a3)
	for _, tc := range []struct {
		name  string
		a, b  []byte
		equal bool
	}{
		{"same", utf8CN("Intel"), utf8CN("Intel"), true},
		{"letter case", utf8CN("Intel"), utf8CN("INTEL"), true},
		{"repeated spaces", utf8CN("In tel"), utf8CN("In   tel"), true},
		{"tab is not a space", utf8CN("In tel"), utf8CN("In\ttel"), false},
		{"leading space", utf8CN(" Intel"), utf8CN("Intel"), true},
		{"trailing space", utf8CN("Intel "), utf8CN("Intel"), true},
		{"trailing control characters", utf8CN("a \t"), utf8CN("a"), true},
		{"trailing NUL", utf8CN("a\x00"), utf8CN("a"), true},
		{"escaped leading hash", utf8CN("#Intel"), utf8CN("\\#Intel"), false},
		{"PrintableString and UTF8String", cnName(tagPrintable, "Intel"), utf8CN("intel"), true},
		{"IA5String compared by DER", cnName(tagIA5, "Intel"), utf8CN("Intel"), false},
		{"IA5String with same DER", cnName(tagIA5, "Intel"), cnName(tagIA5, "Intel"), true},
		{"IA5String in other case", cnName(tagIA5, "Intel"), cnName(tagIA5, "intel"), false},
		{"type without keyword compared by DER",
			encodeTestName([]testAVA{{testOIDSurname(), tagUTF8, "Intel"}}),
			encodeTestName([]testAVA{{testOIDSurname(), tagUTF8, "intel"}}), false},
		{"domain component has a keyword",
			encodeTestName([]testAVA{{testOIDDC(), tagUTF8, "Intel"}}),
			encodeTestName([]testAVA{{testOIDDC(), tagUTF8, "intel"}}), true},
		{"organizational unit letter case and string type",
			encodeTestName([]testAVA{{testOIDOU(), tagPrintable, "Sgx"}}),
			encodeTestName([]testAVA{{testOIDOU(), tagUTF8, "SGX"}}), true},
		{"street letter case and spaces",
			encodeTestName([]testAVA{{testOIDStreet(), tagUTF8, "Main St"}}),
			encodeTestName([]testAVA{{testOIDStreet(), tagUTF8, "MAIN  st"}}), true},
		{"user id letter case and string type",
			encodeTestName([]testAVA{{testOIDUID(), tagPrintable, "abc"}}),
			encodeTestName([]testAVA{{testOIDUID(), tagUTF8, "ABC"}}), true},
		{"keyword and OID attributes of an RDN in other order",
			encodeTestName([]testAVA{{testOIDSurname(), tagUTF8, "b"}, {testOIDOU(), tagUTF8, "a"}}),
			encodeTestName([]testAVA{{testOIDOU(), tagUTF8, "A"}, {testOIDSurname(), tagUTF8, "b"}}), true},
		{"type with an arc of 2^32",
			encodeTestName([]testAVA{{testOIDLargeArc(), tagUTF8, "x"}}),
			encodeTestName([]testAVA{{testOIDLargeArc(), tagUTF8, "x"}}), true},
		{"type with an arc of 2^32 compared by DER",
			encodeTestName([]testAVA{{testOIDLargeArc(), tagUTF8, "x"}}),
			encodeTestName([]testAVA{{testOIDLargeArc(), tagUTF8, "X"}}), false},
		{"sharp s", utf8CN("Stra" + cps(0xdf) + "e"), utf8CN("STRASSE"), true},
		{"ligature", utf8CN(cps(0xfb01) + "x"), utf8CN("FIX"), true},
		{"Kelvin sign", utf8CN(cps(0x212a)), utf8CN("k"), true},
		{"fullwidth letter", utf8CN(cps(0xff21)), utf8CN("a"), true},
		{"long s", utf8CN(cps(0x17f)), utf8CN("s"), true},
		{"capital I with dot", utf8CN(cps(0x130)), utf8CN("i" + cps(0x307)), true},
		{"decomposed accent", utf8CN("e" + cps(0x301)), utf8CN(cps(0xe9)), true},
		{"order of combining marks", utf8CN("a" + cps(0x301, 0x316)), utf8CN("a" + cps(0x316, 0x301)), true},
		{"final sigma", utf8CN("a" + sigma), utf8CN("a" + cps(0x3c2)), true},
		{"small sigma at the end", utf8CN("a" + cps(0x3c3)), utf8CN("a" + cps(0x3c2)), true},
		// Java decides whether a capital sigma is final with its word break iterator. A digit does not end the
		// word, so the sigma of a1 followed by sigma is final, as the lunate sigma symbol is after NFKD.
		{"final sigma after a digit", utf8CN("a1" + sigma), utf8CN("a1" + cps(0x3f2)), true},
		{"final sigma after a digit, mathematical", utf8CN("a1" + sigma), utf8CN("a1" + cps(0x1d6d3)), true},
		{"small sigma after a digit", utf8CN("a1" + cps(0x3c3)), utf8CN("a1" + cps(0x3f2)), true},
		{"final sigma, other letter case", utf8CN("a1" + sigma), utf8CN("A1" + cps(0x3c2)), true},
		{"sigma followed by a digit and a letter", utf8CN("a" + sigma + "1b"), utf8CN("a" + cps(0x3f2) + "1b"), false},
		{"sigma after a space", utf8CN("a " + sigma), utf8CN("a " + cps(0x3f2)), false},
		{"sigma after a colon", utf8CN("a:" + sigma), utf8CN("a:" + cps(0x3f2)), false},
		{"sigma after a full stop", utf8CN("a." + sigma), utf8CN("a." + cps(0x3f2)), true},
		// U+019B and U+0295 are cased letters for Java 21. Go's tables map U+019B to a capital added in Unicode 16
		// and make U+0295 an uncased letter.
		{"sigma after a letter with a later capital", utf8CN(cps(0x19b) + sigma), utf8CN(cps(0x19b, 0x3f2)), true},
		{"sigma after a letter cased in Unicode 15", utf8CN(cps(0x295) + sigma), utf8CN(cps(0x295, 0x3f2)), true},
		// The word break iterator sees the code points not assigned in Unicode 15.0 and the character U+FFFF.
		{"sigma before an unassigned code point", utf8CN("a" + sigma + cps(0x378) + "b"),
			utf8CN("a" + cps(0x3f2, 0x378) + "b"), true},
		{"sigma after an unassigned code point", utf8CN("a" + cps(0x378) + sigma), utf8CN("a" + cps(0x378, 0x3f2)), false},
		{"sigma before U+FFFF", utf8CN("a" + sigma + cps(0xffff) + "b"), utf8CN("a" + cps(0x3f2, 0xffff) + "b"), true},
		// Unicode 16 added U+A7DC as the capital of U+019B. Java 21 does not know it.
		{"letter added after Unicode 15", utf8CN(cps(0x19b)), utf8CN(cps(0xa7dc)), false},
		{"letter added after Unicode 15, other case", utf8CN(cps(0x264)), utf8CN(cps(0xa7cb)), false},
		{"attributes of an RDN in other order",
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, "a"}, {testOIDO(), tagUTF8, "b"}}),
			encodeTestName([]testAVA{{testOIDO(), tagUTF8, "B"}, {testOIDCN(), tagUTF8, "A"}}), true},
		{"RDNs in other order",
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, "a"}}, []testAVA{{testOIDO(), tagUTF8, "b"}}),
			encodeTestName([]testAVA{{testOIDO(), tagUTF8, "b"}}, []testAVA{{testOIDCN(), tagUTF8, "a"}}), false},
		{"one RDN or two",
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, "a"}, {testOIDO(), tagUTF8, "b"}}),
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, "a"}}, []testAVA{{testOIDO(), tagUTF8, "b"}}), false},
		// Java compares the canonical strings, and a fullwidth plus sign becomes a plain one.
		{"plus sign from normalization",
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, "x"}, {testOIDCN(), tagUTF8, "y" + cps(0xff0b) + "cn=z"}}),
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, "x" + cps(0xff0b) + "cn=y"}, {testOIDCN(), tagUTF8, "z"}}),
			true},
		// Java sorts the attributes of an RDN by UTF-16 code units, which puts U+10000 before U+E000.
		// With the plus sign from normalization, the order decides whether the joined forms are equal.
		{"UTF-16 order of attributes",
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, cps(0x10000)},
				{testOIDCN(), tagUTF8, cps(0xe000, 0xff0b) + "cn=" + cps(0xe001)}}),
			encodeTestName([]testAVA{{testOIDCN(), tagUTF8, cps(0x10000, 0xff0b) + "cn=" + cps(0xe000)},
				{testOIDCN(), tagUTF8, cps(0xe001)}}),
			true},
		{"empty name and empty RDN", encodeTestName(), encodeTestName([]testAVA{}), false},
		{"empty names", encodeTestName(), encodeTestName(), true},
		{"malformed", []byte{0x30, 0x01}, []byte{0x30, 0x01}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.equal, EqualX500Names(tc.a, tc.b))
			assert.Equal(t, tc.equal, EqualX500Names(tc.b, tc.a))
		})
	}
}

func TestX500NameCanonical(t *testing.T) {
	der := testDERName("CN", "Intel SGX PCK Platform CA", "O", "Intel Corporation", "L", "Santa Clara",
		"ST", "CA", "C", "US")
	name, err := parseX500Name(der)
	require.NoError(t, err)
	assert.Equal(t, "c=us,st=ca,l=santa clara,o=intel corporation,cn=intel sgx pck platform ca", name.canonical())

	name, err = parseX500Name(encodeTestName([]testAVA{
		{testOIDSurname(), tagUTF8, "X"}, {testOIDO(), tagPrintable, " a,b  + #c "}, {testOIDCN(), tagUTF8, "#d"},
	}))
	require.NoError(t, err)
	assert.Equal(t, `cn=\#d+o=a\,b \+ #c+2.5.4.4=#0c0158`, name.canonical())
}

func TestParseX500NameRejects(t *testing.T) {
	for name, der := range map[string][]byte{
		"empty input":          nil,
		"trailing data":        append(utf8CN("a"), 0),
		"not a set":            {0x30, 0x02, 0x30, 0x00},
		"no value":             {0x30, 0x09, 0x31, 0x07, 0x30, 0x05, 0x06, 0x03, 0x55, 0x04, 0x03},
		"second value":         {0x30, 0x0d, 0x31, 0x0b, 0x30, 0x09, 0x06, 0x03, 0x55, 0x04, 0x03, 0x0c, 0x00, 0x0c, 0x00},
		"truncated value":      {0x30, 0x0b, 0x31, 0x09, 0x30, 0x07, 0x06, 0x03, 0x55, 0x04, 0x03, 0x0c, 0x01},
		"malformed identifier": {0x30, 0x08, 0x31, 0x06, 0x30, 0x04, 0x06, 0x00, 0x0c, 0x00},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseX500Name(der)
			assert.Error(t, err)
		})
	}
}

func TestCompareUTF16(t *testing.T) {
	// U+FF21 is below U+10400 as a code point, but above its lead surrogate U+D801 as a UTF-16 unit.
	assert.Positive(t, compareUTF16(cps(0xff21), cps(0x10400)))
	assert.Negative(t, compareUTF16("a", "b"))
	assert.Negative(t, compareUTF16("a", "ab"))
	assert.Zero(t, compareUTF16("ab", "ab"))
}
