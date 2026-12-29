package crypto

import (
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/asn1"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

const tagNumeric = cryptobyteasn1.Tag(asn1.TagNumericString)

// javaOnlyNames returns names whose attribute values Go's x509 parser rejects and Java's X500Name accepts. Each
// was checked on Temurin 21.0.13 as the issuer of a certificate that Java parses.
func javaOnlyNames() map[string][]byte {
	return map[string][]byte{
		"PrintableString with @":  cnName(tagPrintable, "user@example"),
		"IA5String above 0x7f":    cnName(tagIA5, "caf"+string([]byte{0xe9})),
		"NumericString letter":    cnName(tagNumeric, "12a"),
		"UTF8String invalid byte": utf8CN(string([]byte{0xff})),
	}
}

func TestGoParsesName(t *testing.T) {
	for name, der := range map[string][]byte{
		"UTF8String":      utf8CN("a"),
		"PrintableString": cnName(tagPrintable, "Intel SGX Root CA"),
		"empty name":      {0x30, 0x00},
		"empty RDN":       {0x30, 0x02, 0x31, 0x00},
	} {
		t.Run(name, func(t *testing.T) {
			assert.True(t, goParsesName(der))
			copyName, replaced := parseCopyName(der)
			assert.False(t, replaced)
			assert.Equal(t, der, copyName)
		})
	}
	rejected := javaOnlyNames()
	rejected["odd-length BMPString"] = cnName(cryptobyteasn1.Tag(asn1.TagBMPString), "abc")
	rejected["INTEGER above 64 bits"] = encodeTestName([]testAVA{{testOIDCN(), cryptobyteasn1.INTEGER,
		string([]byte{0x01, 0, 0, 0, 0, 0, 0, 0, 0})}})
	rejected["not a name"] = []byte{0x04, 0x00}
	for name, der := range rejected {
		t.Run(name, func(t *testing.T) {
			assert.False(t, goParsesName(der))
			copyName, replaced := parseCopyName(der)
			assert.True(t, replaced)
			assert.Equal(t, placeholderName(), copyName)
		})
	}
	assert.True(t, goParsesName(placeholderName()))
}

// TestJavaOnlyNames checks certificates and CRLs whose names Go's parser rejects and Java accepts: they are read
// from a parse copy, keep their original names and are compared by those names, as Java compares them.
func TestJavaOnlyNames(t *testing.T) {
	ts := testChainTime().UnixMilli()
	for desc, name := range javaOnlyNames() {
		t.Run(desc, func(t *testing.T) {
			rootKey := newTestKey(t, elliptic.P256())
			rootTemplate := testCATemplate(1, "")
			rootTemplate.RawSubject = name
			rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, rootKey.Public(), rootKey)
			require.NoError(t, err)
			root, err := ParseDERCertificate(rootDER)
			require.NoError(t, err)
			assert.Equal(t, rootDER, root.Raw)
			assert.Equal(t, name, root.RawIssuer)
			assert.Equal(t, name, root.RawSubject)
			assert.Empty(t, root.Issuer.Names)
			assert.Empty(t, root.Subject.Names)
			assert.True(t, EqualX500Names(root.RawIssuer, root.RawSubject))

			single, err := ValidateCertificateChainOffline([][]byte{rootDER}, nil, ts)
			require.NoError(t, err)
			assert.Equal(t, p256PublicKeyBytes(root), single)

			leafTemplate := testLeafTemplate(2, "Leaf")
			leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, root, newTestKey(t,
				elliptic.P256()).Public(), rootKey)
			require.NoError(t, err)
			leaf, err := ParseDERCertificate(leafDER)
			require.NoError(t, err)
			assert.Equal(t, name, leaf.RawIssuer)

			issuer := &testIssuer{key: rootKey, cert: root, der: rootDER}
			crl := defaultTestCRL(issuer)
			crl.entries = []testCRLEntry{{serial: big.NewInt(99), revoked: testCRLThisUpdate()}}
			crlDER := crl.sign(t, rootKey)
			rl, err := parseDERRevocationList(crlDER)
			require.NoError(t, err)
			assert.Equal(t, name, rl.RawIssuer)
			assert.Empty(t, rl.Issuer.Names)
			validity, err := ValidateCRL(crlDER, rootDER, ts)
			require.NoError(t, err)
			assert.Equal(t, big.NewInt(1), validity.Number)
			_, err = ValidateCertificateChainOffline([][]byte{leafDER, rootDER}, [][]byte{crlDER}, ts)
			require.NoError(t, err)

			crl.entries = append(crl.entries, testCRLEntry{serial: big.NewInt(2), revoked: testCRLThisUpdate()})
			_, err = ValidateCertificateChainOffline([][]byte{leafDER, rootDER}, [][]byte{crl.sign(t, rootKey)}, ts)
			assert.ErrorContains(t, err, "certificate is revoked")
		})
	}
}

// TestEqualX500NamesReplacement checks that string values are decoded as Java decodes them, with a replacement
// character for every byte that is not ASCII in a PrintableString and for every ill-formed sequence in a
// UTF8String, before they are compared.
func TestEqualX500NamesReplacement(t *testing.T) {
	replacement := string([]byte{0xef, 0xbf, 0xbd})
	assert.True(t, EqualX500Names(utf8CN(string([]byte{0xff})), utf8CN(replacement)))
	assert.False(t, EqualX500Names(utf8CN(string([]byte{0xff})), utf8CN("")))
	assert.True(t, EqualX500Names(cnName(tagPrintable, "caf"+string([]byte{0xe9})),
		cnName(tagPrintable, "CAF"+string([]byte{0xff}))))
	assert.True(t, EqualX500Names(cnName(tagPrintable, "caf"+string([]byte{0xe9})), utf8CN("caf"+replacement)))
	// An IA5String is compared by its encoding.
	assert.False(t, EqualX500Names(cnName(tagIA5, "caf"+string([]byte{0xe9})),
		cnName(tagIA5, "caf"+string([]byte{0xff}))))
}
