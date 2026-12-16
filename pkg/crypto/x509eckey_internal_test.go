package crypto

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// replaceTestKeyBits replaces the content of the key BIT STRING of the certificate, the unused bits byte
// included, and signs the certificate again with the signer.
func replaceTestKeyBits(t testing.TB, der, bits []byte, signer *ecdsa.PrivateKey) []byte {
	input := cryptobyte.String(der)
	var cert, tbs, spki cryptobyte.String
	require.True(t, input.ReadASN1(&cert, cryptobyteasn1.SEQUENCE))
	require.True(t, cert.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE))
	fields := tbs
	require.True(t, tbs.SkipOptionalASN1(cryptobyteasn1.Tag(0).Constructed().ContextSpecific()))
	require.True(t, tbs.SkipASN1(cryptobyteasn1.INTEGER))
	for range 4 { // Signature algorithm, issuer, validity and subject.
		require.True(t, tbs.SkipASN1(cryptobyteasn1.SEQUENCE))
	}
	require.True(t, tbs.ReadASN1Element(&spki, cryptobyteasn1.SEQUENCE))
	before := fields[:len(fields)-len(tbs)-len(spki)]
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(before)
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddBytes(p256AlgorithmIdentifier())
			b.AddASN1(cryptobyteasn1.BIT_STRING, func(b *cryptobyte.Builder) { b.AddBytes(bits) })
		})
		b.AddBytes(tbs)
	})
	return signTestTBS(t, b.BytesOrPanic(), testOIDECDSAWithSHA256(), crypto.SHA256, signer)
}

type javaP256KeyCase struct {
	name string
	// bits returns the content of the key BIT STRING built from a valid uncompressed point.
	bits func(point []byte) []byte
	// key returns the 64 bytes X || Y that Java reads from the bits, or nil if Java rejects the certificate.
	key func(point []byte) []byte
	// verifies is true if Conscrypt verifies signatures with the key.
	verifies bool
}

func javaP256KeyCases() []javaP256KeyCase {
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	offCurve := func(point []byte) []byte {
		p := bytes.Clone(point)
		p[len(p)-1] ^= 1
		return p
	}
	const unusedBits byte = 3
	masked := func(point []byte) []byte {
		p := bytes.Clone(point)
		p[len(p)-1] &^= 1<<unusedBits - 1
		return p
	}
	allOnes := join([]byte{4}, bytes.Repeat([]byte{0xff}, 64))
	rejected := func([]byte) []byte { return nil }
	parity := func(point []byte) byte { return point[len(point)-1] & 1 }
	negated := func(point []byte) []byte {
		p := elliptic.P256().Params()
		y := new(big.Int).Sub(p.P, new(big.Int).SetBytes(point[1+p256CoordinateSize:]))
		return join(point[1:1+p256CoordinateSize], y.FillBytes(make([]byte, p256CoordinateSize)))
	}
	notOnCurveX := func(point []byte) []byte {
		x := bytes.Clone(point[1 : 1+p256CoordinateSize])
		for {
			if xx, _ := elliptic.UnmarshalCompressed(elliptic.P256(), join([]byte{2}, x)); xx == nil {
				return x
			}
			x[len(x)-1]++
		}
	}
	// Java's answers were taken on Temurin 21.0.13 with Conscrypt 2.10.0 installed, as Scala installs it, and
	// copies of Scala's derCertificate, isP256Key, publicKeyToBytes and validateCertChainOffline. Conscrypt
	// verifies only with a key in the standard 65-byte encoding without unused bits or a compressed one.
	return []javaP256KeyCase{
		{"valid", func(p []byte) []byte { return join([]byte{0}, p) }, func(p []byte) []byte { return p[1:] }, true},
		{"not on the curve", func(p []byte) []byte { return join([]byte{0}, offCurve(p)) },
			func(p []byte) []byte { return offCurve(p)[1:] }, false},
		{"coordinates above the prime", func([]byte) []byte { return join([]byte{0}, allOnes) },
			func([]byte) []byte { return allOnes[1:] }, false},
		{"66 bytes", func(p []byte) []byte { return join([]byte{0}, p, []byte{0xab}) },
			func(p []byte) []byte { return p[1:] }, false},
		{"66 bytes not on the curve", func(p []byte) []byte { return join([]byte{0}, offCurve(p), []byte{0}) },
			func(p []byte) []byte { return offCurve(p)[1:] }, false},
		{"unused bits", func(p []byte) []byte { return join([]byte{unusedBits}, masked(p)) },
			func(p []byte) []byte { return masked(p)[1:] }, false},
		{"unused bits of a valid point", func(p []byte) []byte { return join([]byte{1}, p[:64], []byte{p[64] &^ 1}) },
			func(p []byte) []byte { return join(p[1:64], []byte{p[64] &^ 1}) }, false},
		{"unused bits not zero", func(p []byte) []byte { return join([]byte{unusedBits}, masked(p)[:64], []byte{0x07}) },
			func(p []byte) []byte { return join(masked(p)[1:64], []byte{0}) }, false},
		{"compressed", func(p []byte) []byte { return join([]byte{0, 2 | parity(p)}, p[1:33]) },
			func(p []byte) []byte { return p[1:] }, true},
		{"compressed other parity", func(p []byte) []byte { return join([]byte{0, 3 ^ parity(p)}, p[1:33]) },
			negated, true},
		{"64 bytes", func(p []byte) []byte { return join([]byte{0}, p[:64]) }, rejected, false},
		{"67 bytes", func(p []byte) []byte { return join([]byte{0}, p, []byte{0, 0}) }, rejected, false},
		{"8 unused bits", func(p []byte) []byte { return join([]byte{8}, p) }, rejected, false},
		{"compressed not on the curve", func(p []byte) []byte { return join([]byte{0, 2}, notOnCurveX(p)) },
			rejected, false},
		{"compressed above the prime", func([]byte) []byte { return join([]byte{0, 2}, allOnes[1:33]) },
			rejected, false},
		{"compressed 34 bytes", func(p []byte) []byte { return join([]byte{0, 2 | parity(p)}, p[1:33], []byte{0}) },
			rejected, false},
		{"compressed with unused bits",
			func(p []byte) []byte { return join([]byte{1, 2 | parity(p)}, p[1:32], []byte{p[32] &^ 1}) },
			rejected, false},
		{"infinity", func([]byte) []byte { return []byte{0, 0} }, rejected, false},
		{"hybrid", func(p []byte) []byte { return join([]byte{0, 6 | parity(p)}, p[1:]) }, rejected, false},
	}
}

// TestParseDERCertificateJavaP256Key checks P-256 keys that Java reads and Go's parser rejects or reads
// differently: Java takes any point, even one that is not on the curve, ignores a 66th byte, clears unused bits
// and, through Conscrypt, reads a valid compressed point. Such a key is returned as Java returns it; only a
// compressed one verifies signatures, as with Conscrypt.
func TestParseDERCertificateJavaP256Key(t *testing.T) {
	rootKey := newTestKey(t, elliptic.P256())
	root := newTestCertificate(t, testCATemplate(1, "Key Root"), rootKey)
	leafKey := newTestKey(t, elliptic.P256())
	leafTemplate := testLeafTemplate(2, "Key Leaf")
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, root.cert, leafKey.Public(), rootKey)
	require.NoError(t, err)
	crl := defaultTestCRL(root).sign(t, rootKey)
	ts := testChainTime().UnixMilli()
	leafPoint, err := leafKey.PublicKey.Bytes()
	require.NoError(t, err)
	rootPoint, err := rootKey.PublicKey.Bytes()
	require.NoError(t, err)
	for _, tc := range javaP256KeyCases() {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.key(leafPoint)
			leaf := replaceTestKeyBits(t, leafDER, tc.bits(leafPoint), rootKey)
			cert, pErr := ParseDERCertificate(leaf)
			single, sErr := ValidateCertificateChainOffline([][]byte{leaf}, nil, ts)
			chain, cErr := ValidateCertificateChainOffline([][]byte{leaf, root.der}, [][]byte{crl}, ts)
			const parseErr = "failed to parse certificates"
			if want == nil {
				assert.ErrorContains(t, pErr, parseErr)
				assert.ErrorContains(t, sErr, parseErr)
				assert.ErrorContains(t, cErr, parseErr)
			} else {
				require.NoError(t, pErr)
				assert.True(t, IsP256Key(cert))
				assert.Equal(t, leaf, cert.Raw)
				assert.Equal(t, want, p256PublicKeyBytes(cert))
				require.NoError(t, sErr)
				assert.Equal(t, want, single)
				require.NoError(t, cErr) // The leaf's key verifies nothing in the chain.
				assert.Equal(t, want, chain)
			}
			// The root's key verifies the CRL and the leaf, which only a key equal to the real one passes.
			anchor := replaceTestKeyBits(t, root.der, tc.bits(rootPoint), rootKey)
			_, aErr := ValidateCertificateChainOffline([][]byte{leafDER, anchor}, [][]byte{crl}, ts)
			switch {
			case tc.verifies && bytes.Equal(tc.key(rootPoint), rootPoint[1:]):
				assert.NoError(t, aErr)
			case want == nil:
				assert.ErrorContains(t, aErr, parseErr)
			default: // The CRL is checked first, with the root's key.
				assert.ErrorContains(t, aErr, "CRL validation failed")
			}
			_, vErr := ValidateCRL(crl, anchor, ts)
			assert.Equal(t, aErr == nil, vErr == nil)
		})
	}
}

// TestParseDERCertificateConstructedUniqueID checks that the extensions after a unique identifier in the
// constructed form, which Go's parser misses, are read as Java reads them, also together with a key that Go reads
// from a parse copy, and that the result keeps the original encodings.
func TestParseDERCertificateConstructedUniqueID(t *testing.T) {
	signer := newTestKey(t, elliptic.P256())
	key := newTestKey(t, elliptic.P256())
	keyUsage := testExtension(oidExtensionKeyUsage(), true, []byte{0x03, 0x02, 0x07, 0x80}) // digitalSignature.
	der := testTBSCertificate{version: 3, issuer: testDERName("CN", "Issuer"), subject: testDERName("CN", "Leaf"),
		key: key, after: func(b *cryptobyte.Builder) {
			b.AddBytes([]byte{0xa1, 0x01, 0x00})
			testCertExtensions(keyUsage)(b)
		}}.sign(t, signer)
	point, err := key.PublicKey.Bytes()
	require.NoError(t, err)
	compressed := append([]byte{compressedEvenPrefix | point[len(point)-1]&1}, point[1:1+p256CoordinateSize]...)
	for name, cert := range map[string][]byte{
		"valid key":      der,
		"compressed key": replaceTestKeyBits(t, der, append([]byte{0}, compressed...), signer),
	} {
		t.Run(name, func(t *testing.T) {
			c, pErr := ParseDERCertificate(cert)
			require.NoError(t, pErr)
			assert.Equal(t, cert, c.Raw)
			assert.Len(t, c.Extensions, 1)
			assert.Equal(t, x509.KeyUsageDigitalSignature, c.KeyUsage)
			assert.Equal(t, point[1:], p256PublicKeyBytes(c))
			assert.NoError(t, verifyJavaCertificateSignature(c, &signer.PublicKey))
		})
	}
}
