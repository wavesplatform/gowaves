package crypto_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

func TestCertificateLoadOK(t *testing.T) {
	certificates, revocations := loadCertificatesAndRevocations(t, "testdata/tdx-cert-chain.pem")
	require.Len(t, certificates, 3)
	require.Len(t, revocations, 2)

	ts, err := time.Parse(time.DateTime, "2026-01-28 10:00:00")
	require.NoError(t, err)
	cert, err := crypto.LoadCertificate(certificates, revocations, ts)
	require.NoError(t, err)
	assert.Equal(t, "1172209109816287419860867609178890002503945525584", cert.SerialNumber.String())
}

func TestCertificateLoadFail(t *testing.T) {
	certificates, revocations := loadCertificatesAndRevocations(t, "testdata/tdx-cert-chain-revoked.pem")
	require.Len(t, certificates, 3)
	require.Len(t, revocations, 2)

	ts, err := time.Parse(time.DateTime, "2026-01-28 10:00:00")
	require.NoError(t, err)
	_, err = crypto.LoadCertificate(certificates, revocations, ts)
	require.ErrorContains(t, err, "certificate 617541246249385134247112490868883435491767640079 is revoked")
}

func TestSGXFixturesSignatureAlgorithms(t *testing.T) {
	certificateTests := []struct {
		file string
		alg  x509.SignatureAlgorithm
	}{
		{"sgx-cert.bin", x509.ECDSAWithSHA256},
		{"platform-cert.bin", x509.ECDSAWithSHA256},
		{"root-cert.bin", x509.ECDSAWithSHA256},
		{"rsa-pss-cert.der", x509.SHA256WithRSAPSS},
	}
	for _, test := range certificateTests {
		t.Run(test.file, func(t *testing.T) {
			certificates, err := crypto.ParseCertificates([][]byte{readTestData(t, test.file)})
			require.NoError(t, err)
			require.Len(t, certificates, 1)
			assert.Equal(t, test.alg, certificates[0].SignatureAlgorithm)
		})
	}
	revocationListTests := []struct {
		file string
		alg  x509.SignatureAlgorithm
	}{
		{"IntelSGXRootCA.der", x509.ECDSAWithSHA256},
		{"pckcrl", x509.ECDSAWithSHA256},
		{"rsa-crl.der", x509.SHA256WithRSA}, // A v1 CRL, accepted by the parser as in Java.
	}
	for _, test := range revocationListTests {
		t.Run(test.file, func(t *testing.T) {
			lists, err := crypto.ParseRevocationLists([][]byte{readTestData(t, test.file)})
			require.NoError(t, err)
			require.Len(t, lists, 1)
			assert.Equal(t, test.alg, lists[0].SignatureAlgorithm)
		})
	}
	t.Run("qe-report", func(t *testing.T) {
		assert.Len(t, readTestData(t, "qe-report.bin"), 384)
		assert.Len(t, readTestData(t, "qe-report.sig.bin"), 64)
	})
}

// sgxFixturesTimestamp is the reference time of the Scala SGX fixtures (2026-01-27T07:31:58.3Z).
const sgxFixturesTimestamp = 1769499118300

func loadSGXFixtures(t testing.TB) ([]*x509.Certificate, []*x509.RevocationList) {
	certificates, err := crypto.ParseCertificates([][]byte{
		readTestData(t, "sgx-cert.bin"),
		readTestData(t, "platform-cert.bin"),
		readTestData(t, "root-cert.bin"),
	})
	require.NoError(t, err)
	revocations, err := crypto.ParseRevocationLists([][]byte{
		readTestData(t, "IntelSGXRootCA.der"),
		readTestData(t, "pckcrl"),
	})
	require.NoError(t, err)
	return certificates, revocations
}

func TestLoadCertificateSGXChainOK(t *testing.T) {
	certificates, revocations := loadSGXFixtures(t)
	cert, err := crypto.LoadCertificate(certificates, revocations, time.UnixMilli(sgxFixturesTimestamp))
	require.NoError(t, err)
	assert.Equal(t, certificates[0], cert)

	pk, err := crypto.CertificatePublicKeyToBytes(cert)
	require.NoError(t, err)
	require.Len(t, pk, crypto.P256RawPubKeySize)
	digest := sha256.Sum256(readTestData(t, "qe-report.bin"))
	ok, err := crypto.SecP256Verify(digest[:], pk, readTestData(t, "qe-report.sig.bin"))
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestLoadCertificateSGXChainRejected(t *testing.T) {
	ts := time.UnixMilli(sgxFixturesTimestamp)
	t.Run("intermediate as root", func(t *testing.T) {
		certificates, revocations := loadSGXFixtures(t)
		_, err := crypto.LoadCertificate(certificates[:2], revocations[1:], ts)
		require.ErrorContains(t, err, "Intel SGX Root CA")
	})
	t.Run("root without leaf", func(t *testing.T) {
		certificates, _ := loadSGXFixtures(t)
		_, err := crypto.LoadCertificate(certificates[2:], nil, ts)
		require.ErrorContains(t, err, "at least two certificates")
	})
	t.Run("empty chain", func(t *testing.T) {
		_, err := crypto.LoadCertificate(nil, nil, ts)
		require.ErrorContains(t, err, "at least two certificates")
	})
	t.Run("RSA-PSS leaf", func(t *testing.T) {
		certificates, revocations := loadSGXFixtures(t)
		leaf, err := crypto.ParseCertificates([][]byte{readTestData(t, "rsa-pss-cert.der")})
		require.NoError(t, err)
		certificates[0] = leaf[0]
		_, err = crypto.LoadCertificate(certificates, revocations, ts)
		require.ErrorContains(t, err, "certificate signatures must use ECDSA with SHA-256")
	})
	t.Run("RSA CRL", func(t *testing.T) {
		certificates, _ := loadSGXFixtures(t)
		revocations, err := crypto.ParseRevocationLists([][]byte{
			readTestData(t, "IntelSGXRootCA.der"), readTestData(t, "rsa-crl.der"),
		})
		require.NoError(t, err)
		_, err = crypto.LoadCertificate(certificates, revocations, ts)
		require.ErrorContains(t, err, "CRL signatures must use ECDSA with SHA-256")
	})
	t.Run("non-ECDSA CRL", func(t *testing.T) {
		// Check the CRL algorithm rule itself on a parsed CRL with a substituted algorithm.
		certificates, revocations := loadSGXFixtures(t)
		rl := *revocations[1]
		rl.SignatureAlgorithm = x509.SHA256WithRSA
		revocations[1] = &rl
		_, err := crypto.LoadCertificate(certificates, revocations, ts)
		require.ErrorContains(t, err, "CRL signatures must use ECDSA with SHA-256")
	})
	t.Run("non-ECDSA root", func(t *testing.T) {
		// The root's algorithm is checked as well; the substituted root keeps its pinned encoding.
		certificates, revocations := loadSGXFixtures(t)
		root := *certificates[2]
		root.SignatureAlgorithm = x509.SHA256WithRSA
		certificates[2] = &root
		_, err := crypto.LoadCertificate(certificates, revocations, ts)
		require.ErrorContains(t, err, "certificate signatures must use ECDSA with SHA-256")
	})
}

func TestLoadCertificateSGXChainPKIXParity(t *testing.T) {
	// The expected outcomes are those of Java PKIX as used by Scala P256Curve.validateCertChain.
	ts := time.UnixMilli(sgxFixturesTimestamp)
	certificates, revocations := loadSGXFixtures(t)
	sgx, platform, root := certificates[0], certificates[1], certificates[2]
	rootCRL, pckCRL := revocations[0], revocations[1]
	foreignCRL := foreignRevocationList(t)
	pckNextUpdate := time.Date(2026, time.February, 22, 9, 32, 17, 0, time.UTC)
	pckThisUpdate := time.Date(2026, time.January, 23, 9, 32, 17, 0, time.UTC)
	const skew = 15 * time.Minute
	withoutNextUpdate := *pckCRL
	withoutNextUpdate.NextUpdate = time.Time{} // The signature covers the raw TBS bytes, so it still verifies.
	for _, test := range []struct {
		name  string
		certs []*x509.Certificate
		crls  []*x509.RevocationList
		ts    time.Time
		err   string
	}{
		{"CRLs in reverse order", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{pckCRL, rootCRL}, ts, ""},
		{"root CRL twice leaves the leaf unchecked", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, rootCRL}, ts, "could not determine revocation status"},
		{"PCK CRL twice leaves the intermediate unchecked", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{pckCRL, pckCRL}, ts, "could not determine revocation status"},
		{"intermediate twice", []*x509.Certificate{sgx, platform, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL, pckCRL}, ts, "certificate 1 is not issued by the next certificate"},
		{"root in the middle", []*x509.Certificate{sgx, root, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL, pckCRL}, ts, "certificate 0 is not issued by the next certificate"},
		{"leaf and intermediate swapped", []*x509.Certificate{platform, sgx, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, ts, "certificate 0 is not issued by the next certificate"},
		{"leaf directly under root", []*x509.Certificate{sgx, root},
			[]*x509.RevocationList{rootCRL}, ts, "certificate 0 is not issued by the next certificate"},
		// The self-signed root does not count in the path length, Java accepts it as a path certificate.
		{"root twice", []*x509.Certificate{sgx, platform, root, root},
			[]*x509.RevocationList{rootCRL, rootCRL, pckCRL}, ts, ""},
		{"CRL of another issuer is ignored", []*x509.Certificate{sgx, platform, root, root},
			[]*x509.RevocationList{rootCRL, pckCRL, foreignCRL}, ts, ""},
		{"CRL of another issuer does not cover a certificate", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{pckCRL, foreignCRL}, ts, "could not determine revocation status"},
		{"CRL without next update", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, &withoutNextUpdate}, ts, "could not determine revocation status"},
		{"stale CRL within clock skew", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, pckNextUpdate.Add(skew), ""},
		{"stale CRL beyond clock skew", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, pckNextUpdate.Add(skew + time.Millisecond),
			"could not determine revocation status"},
		{"inactive CRL within clock skew", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, pckThisUpdate.Add(-skew), ""},
		{"inactive CRL beyond clock skew", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, pckThisUpdate.Add(-skew - time.Millisecond),
			"could not determine revocation status"},
		// The CRLs are current at the Unix epoch only within the skew, so the certificate validity fails first.
		{"timestamp before certificate validity", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, time.UnixMilli(0), "failed to verify certificate chain"},
		{"timestamp after certificate expiry", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, time.UnixMilli(2000000000000), "failed to verify certificate chain"},
		{"too few CRLs", []*x509.Certificate{sgx, platform, root},
			[]*x509.RevocationList{rootCRL}, ts, "one less than"},
		{"too many CRLs", []*x509.Certificate{platform, root},
			[]*x509.RevocationList{rootCRL, pckCRL}, ts, "one less than"},
		// Only Gowaves requires the SGX extension on the leaf, Scala accepts this chain (see the plan Post-Completion).
		{"leaf without SGX extension", []*x509.Certificate{platform, root},
			[]*x509.RevocationList{rootCRL}, ts, "certificate is missing SGX Extensions"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cert, err := crypto.LoadCertificate(test.certs, test.crls, test.ts)
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				assert.Nil(t, cert)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, sgx, cert)
		})
	}
}

// foreignCA creates a self-signed ECDSA P-256 CA that is not in the Intel SGX chain.
func foreignCA(t testing.TB) (*x509.Certificate, *ecdsa.PrivateKey) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Foreign CA"},
		NotBefore:             time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2040, time.January, 1, 0, 0, 0, 0, time.UTC),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCRLSign | x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	require.NoError(t, err)
	issuer, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return issuer, key
}

// foreignRevocationList creates a current ECDSA-SHA256 CRL of a CA that is not in the Intel SGX chain.
func foreignRevocationList(t testing.TB) *x509.RevocationList {
	issuer, key := foreignCA(t)
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:             big.NewInt(1),
		ThisUpdate:         time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		NextUpdate:         time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC),
		SignatureAlgorithm: x509.ECDSAWithSHA256,
	}, issuer, key)
	require.NoError(t, err)
	rl, err := x509.ParseRevocationList(der)
	require.NoError(t, err)
	return rl
}

// encodeRevocationList builds and signs a current ECDSA-SHA256 CRL without extensions. A negative version
// omits the version field (a v1 CRL), the issuer is the DER encoding of the issuer name.
func encodeRevocationList(t testing.TB, key *ecdsa.PrivateKey, version int, issuer []byte) []byte {
	return encodeRevocationListWithAlgorithm(t, key, version, issuer, ecdsaWithSHA256Algorithm())
}

// ecdsaWithSHA256Algorithm is the DER encoding of the ecdsa-with-SHA256 algorithm identifier without parameters.
func ecdsaWithSHA256Algorithm() []byte {
	return []byte{0x30, 0x0a, 0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x04, 0x03, 0x02}
}

// encodeRevocationListWithAlgorithm is encodeRevocationList with the given DER encoding of the signature algorithm
// identifier, used both inside and outside the signed part.
func encodeRevocationListWithAlgorithm(
	t testing.TB, key *ecdsa.PrivateKey, version int, issuer, algorithmDER []byte,
) []byte {
	algorithm := asn1.RawValue{FullBytes: algorithmDER}
	var fields []any
	if version >= 0 {
		fields = append(fields, version)
	}
	fields = append(fields, algorithm, asn1.RawValue{FullBytes: issuer},
		time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC))
	var content []byte
	for _, f := range fields {
		b, err := asn1.Marshal(f)
		require.NoError(t, err)
		content = append(content, b...)
	}
	tbs, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true,
		Bytes: content})
	require.NoError(t, err)
	digest := sha256.Sum256(tbs)
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	require.NoError(t, err)
	der, err := asn1.Marshal(struct {
		TBS       asn1.RawValue
		Algorithm asn1.RawValue
		Signature asn1.BitString
	}{asn1.RawValue{FullBytes: tbs}, algorithm, asn1.BitString{Bytes: signature, BitLength: 8 * len(signature)}})
	require.NoError(t, err)
	return der
}

func TestParseRevocationListsJavaParity(t *testing.T) {
	// The expected outcomes are those of Java's X509CRLImpl, which Scala uses to parse the CRLs.
	ca, key := foreignCA(t)
	t.Run("v1 CRL", func(t *testing.T) {
		der := encodeRevocationList(t, key, -1, ca.RawSubject)
		_, err := x509.ParseRevocationList(der)
		require.ErrorContains(t, err, "unsupported crl version") // Go alone rejects it.
		rls, err := crypto.ParseRevocationLists([][]byte{der})
		require.NoError(t, err)
		require.Len(t, rls, 1)
		assert.Equal(t, der, rls[0].Raw)
		assert.Equal(t, x509.ECDSAWithSHA256, rls[0].SignatureAlgorithm)
		assert.Equal(t, ca.RawSubject, rls[0].RawIssuer)
		require.NoError(t, rls[0].CheckSignatureFrom(ca)) // The signature covers the original encoding.
	})
	t.Run("v2 CRL", func(t *testing.T) {
		rls, err := crypto.ParseRevocationLists([][]byte{encodeRevocationList(t, key, 1, ca.RawSubject)})
		require.NoError(t, err)
		require.Len(t, rls, 1)
		require.NoError(t, rls[0].CheckSignatureFrom(ca))
	})
	t.Run("explicit v1 version", func(t *testing.T) {
		_, err := crypto.ParseRevocationLists([][]byte{encodeRevocationList(t, key, 0, ca.RawSubject)})
		require.ErrorContains(t, err, "unsupported crl version")
	})
	t.Run("empty issuer", func(t *testing.T) {
		emptyName := []byte{0x30, 0x00}
		_, err := crypto.ParseRevocationLists([][]byte{encodeRevocationList(t, key, 1, emptyName)})
		require.ErrorContains(t, err, "empty issuer name")
		_, err = crypto.ParseRevocationLists([][]byte{encodeRevocationList(t, key, -1, emptyName)})
		require.ErrorContains(t, err, "empty issuer name")
	})
	t.Run("malformed v1 CRL", func(t *testing.T) {
		malformedIssuer := []byte{0x02, 0x01, 0x00} // INTEGER instead of a Name.
		_, err := crypto.ParseRevocationLists([][]byte{encodeRevocationList(t, key, -1, malformedIssuer)})
		require.ErrorContains(t, err, "malformed issuer")
		der := encodeRevocationList(t, key, -1, ca.RawSubject)
		_, err = crypto.ParseRevocationLists([][]byte{der[:len(der)-1]})
		require.ErrorContains(t, err, "malformed crl")
	})
	t.Run("v1 CRL in an unused slot", func(t *testing.T) {
		// Both the intermediate and the repeated root are covered by the root CRL, so the third CRL is not used.
		certificates, revocations := loadSGXFixtures(t)
		v1, err := crypto.ParseRevocationLists([][]byte{encodeRevocationList(t, key, -1, ca.RawSubject)})
		require.NoError(t, err)
		chain := []*x509.Certificate{certificates[0], certificates[1], certificates[2], certificates[2]}
		cert, err := crypto.LoadCertificate(chain, append(revocations, v1[0]), time.UnixMilli(sgxFixturesTimestamp))
		require.NoError(t, err)
		assert.Equal(t, certificates[0], cert)
	})
}

// appendToSignedEnvelope appends the extra bytes inside the outer SEQUENCE of a certificate or CRL, after
// the signature. The signed part is unchanged, so the signature stays valid.
func appendToSignedEnvelope(t testing.TB, der, extra []byte) []byte {
	input := cryptobyte.String(der)
	var content cryptobyte.String
	require.True(t, input.ReadASN1(&content, cryptobyteasn1.SEQUENCE))
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(content)
		b.AddBytes(extra)
	})
	r, err := b.Bytes()
	require.NoError(t, err)
	return r
}

func TestParseSignedEnvelopeJavaParity(t *testing.T) {
	// The expected outcomes are those of Java's X509CertImpl, X509CRLImpl and AlgorithmId, which Scala uses
	// to parse the inputs. Go's parsers accept all the rejected inputs below.
	extra := []byte{0x02, 0x01, 0x00} // INTEGER 0.
	t.Run("certificate with data after the signature", func(t *testing.T) {
		der := appendToSignedEnvelope(t, readTestData(t, "sgx-cert.bin"), extra)
		_, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		_, err = crypto.ParseCertificates([][]byte{der})
		require.ErrorContains(t, err, "signed data overrun")
	})
	t.Run("CRL with data after the signature", func(t *testing.T) {
		der := appendToSignedEnvelope(t, readTestData(t, "pckcrl"), extra)
		_, err := x509.ParseRevocationList(der)
		require.NoError(t, err)
		_, err = crypto.ParseRevocationLists([][]byte{der})
		require.ErrorContains(t, err, "signed data overrun")
	})
	ca, key := foreignCA(t)
	t.Run("v1 CRL with data after the signature", func(t *testing.T) {
		der := appendToSignedEnvelope(t, encodeRevocationList(t, key, -1, ca.RawSubject), extra)
		_, err := crypto.ParseRevocationLists([][]byte{der})
		require.ErrorContains(t, err, "signed data overrun")
	})
	oid := ecdsaWithSHA256Algorithm()[2:]
	algorithm := func(content ...byte) []byte {
		return append([]byte{0x30, byte(len(oid) + len(content))}, append(append([]byte{}, oid...), content...)...)
	}
	for _, test := range []struct {
		name      string
		algorithm []byte
		err       string
	}{
		{"algorithm without parameters", ecdsaWithSHA256Algorithm(), ""},
		{"algorithm with NULL parameters", algorithm(0x05, 0x00), ""},
		{"algorithm with invalid NULL parameters", algorithm(0x05, 0x01, 0x00), "invalid NULL"},
		{"algorithm with data after the parameters", algorithm(0x05, 0x00, 0x02, 0x01, 0x00),
			"signature algorithm identifier overrun"},
	} {
		t.Run(test.name, func(t *testing.T) {
			der := encodeRevocationListWithAlgorithm(t, key, 1, ca.RawSubject, test.algorithm)
			rl, err := x509.ParseRevocationList(der)
			require.NoError(t, err)
			require.Equal(t, x509.ECDSAWithSHA256, rl.SignatureAlgorithm)
			rls, err := crypto.ParseRevocationLists([][]byte{der})
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				return
			}
			require.NoError(t, err)
			require.NoError(t, rls[0].CheckSignatureFrom(ca))
		})
	}
	t.Run("overrun in one of the CRLs", func(t *testing.T) {
		// Java fails to parse the third CRL, so the whole list is rejected before any check of the chain.
		der := encodeRevocationListWithAlgorithm(t, key, 1, ca.RawSubject, algorithm(0x05, 0x00, 0x02, 0x01, 0x00))
		_, err := crypto.ParseRevocationLists([][]byte{
			readTestData(t, "IntelSGXRootCA.der"), readTestData(t, "pckcrl"), der,
		})
		require.ErrorContains(t, err, "signature algorithm identifier overrun")
	})
}

// replaceOuterAlgorithm replaces the signature algorithm identifier outside the signed part of a certificate or
// CRL. The signed part is unchanged, so the signature stays valid.
func replaceOuterAlgorithm(t testing.TB, der, algorithm []byte) []byte {
	input := cryptobyte.String(der)
	var content, tbs, signature cryptobyte.String
	require.True(t, input.ReadASN1(&content, cryptobyteasn1.SEQUENCE))
	require.True(t, content.ReadASN1Element(&tbs, cryptobyteasn1.SEQUENCE))
	require.True(t, content.SkipASN1(cryptobyteasn1.SEQUENCE))
	require.True(t, content.ReadASN1Element(&signature, cryptobyteasn1.BIT_STRING))
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(tbs)
		b.AddBytes(algorithm)
		b.AddBytes(signature)
		b.AddBytes(content)
	})
	r, err := b.Bytes()
	require.NoError(t, err)
	return r
}

func TestParseSignatureAlgorithmMismatchJavaParity(t *testing.T) {
	// Java's X509CertImpl and X509CRLImpl compare the inner and outer signature algorithm identifiers with
	// AlgorithmId.equals, which treats empty NULL parameters as absent. Go's parsers compare the encodings.
	// The outer identifier is not signed, so it can be changed in the Intel fixtures.
	oid := ecdsaWithSHA256Algorithm()[2:]
	algorithm := func(oid []byte, content ...byte) []byte {
		return append([]byte{0x30, byte(len(oid) + len(content))}, append(append([]byte{}, oid...), content...)...)
	}
	withNull := algorithm(oid, 0x05, 0x00)
	ecdsaWithSHA384 := algorithm([]byte{0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x04, 0x03, 0x03})
	withParameters := algorithm(oid, 0x02, 0x01, 0x00)
	ts := time.UnixMilli(sgxFixturesTimestamp)

	t.Run("leaf certificate with NULL parameters outside", func(t *testing.T) {
		original := readTestData(t, "sgx-cert.bin")
		der := replaceOuterAlgorithm(t, original, withNull)
		_, err := x509.ParseCertificate(der)
		require.ErrorContains(t, err, "inner and outer signature algorithm identifiers don't match")
		certificates, revocations := loadSGXFixtures(t)
		parsed, err := crypto.ParseCertificates([][]byte{der})
		require.NoError(t, err)
		assert.Equal(t, der, parsed[0].Raw)
		certificates[0] = parsed[0]
		cert, err := crypto.LoadCertificate(certificates, revocations, ts)
		require.NoError(t, err)
		assert.Equal(t, parsed[0], cert)
	})
	t.Run("root certificate with NULL parameters outside", func(t *testing.T) {
		// Java hashes the original encoding, so the root no longer matches the pin.
		der := replaceOuterAlgorithm(t, readTestData(t, "root-cert.bin"), withNull)
		certificates, revocations := loadSGXFixtures(t)
		parsed, err := crypto.ParseCertificates([][]byte{der})
		require.NoError(t, err)
		certificates[2] = parsed[0]
		_, err = crypto.LoadCertificate(certificates, revocations, ts)
		require.ErrorContains(t, err, "certificate chain must end at the Intel SGX Root CA")
	})
	t.Run("PCK CRL with NULL parameters outside", func(t *testing.T) {
		der := replaceOuterAlgorithm(t, readTestData(t, "pckcrl"), withNull)
		certificates, revocations := loadSGXFixtures(t)
		parsed, err := crypto.ParseRevocationLists([][]byte{der})
		require.NoError(t, err)
		assert.Equal(t, der, parsed[0].Raw)
		revocations[1] = parsed[0]
		_, err = crypto.LoadCertificate(certificates, revocations, ts)
		require.NoError(t, err)
	})
	ca, key := foreignCA(t)
	t.Run("CRL with NULL parameters inside only", func(t *testing.T) {
		der := replaceOuterAlgorithm(t, encodeRevocationListWithAlgorithm(t, key, 1, ca.RawSubject, withNull),
			ecdsaWithSHA256Algorithm())
		rls, err := crypto.ParseRevocationLists([][]byte{der})
		require.NoError(t, err)
		require.NoError(t, rls[0].CheckSignatureFrom(ca))
	})
	t.Run("v1 CRL with NULL parameters outside", func(t *testing.T) {
		original := encodeRevocationList(t, key, -1, ca.RawSubject)
		der := replaceOuterAlgorithm(t, original, withNull)
		rls, err := crypto.ParseRevocationLists([][]byte{der})
		require.NoError(t, err)
		assert.Equal(t, der, rls[0].Raw)
		require.NoError(t, rls[0].CheckSignatureFrom(ca))
	})
	for _, test := range []struct {
		name      string
		algorithm []byte
	}{
		{"different algorithm outside", ecdsaWithSHA384},
		{"different parameters outside", withParameters},
	} {
		t.Run("certificate with "+test.name, func(t *testing.T) {
			der := replaceOuterAlgorithm(t, readTestData(t, "sgx-cert.bin"), test.algorithm)
			_, err := crypto.ParseCertificates([][]byte{der})
			require.ErrorContains(t, err, "inner and outer signature algorithm identifiers don't match")
		})
		t.Run("CRL with "+test.name, func(t *testing.T) {
			der := replaceOuterAlgorithm(t, readTestData(t, "pckcrl"), test.algorithm)
			_, err := crypto.ParseRevocationLists([][]byte{der})
			require.ErrorContains(t, err, "inner and outer signature algorithm identifiers don't match")
		})
	}
}

// withUnusedBits sets the number of unused bits of the outer signature BIT STRING of a certificate or CRL,
// keeping the signature bytes in place, and sets these bits to one if requested.
func withUnusedBits(t testing.TB, der []byte, unused byte, set bool) []byte {
	input := cryptobyte.String(der)
	var content, tbs, algorithm, signature cryptobyte.String
	require.True(t, input.ReadASN1(&content, cryptobyteasn1.SEQUENCE))
	require.True(t, content.ReadASN1Element(&tbs, cryptobyteasn1.SEQUENCE))
	require.True(t, content.ReadASN1Element(&algorithm, cryptobyteasn1.SEQUENCE))
	require.True(t, content.ReadASN1(&signature, cryptobyteasn1.BIT_STRING))
	bits := bytes.Clone(signature)
	bits[0] = unused
	if set {
		bits[len(bits)-1] |= byte(0xff) >> (8 - unused)
	}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(tbs)
		b.AddBytes(algorithm)
		b.AddASN1(cryptobyteasn1.BIT_STRING, func(b *cryptobyte.Builder) { b.AddBytes(bits) })
		b.AddBytes(content)
	})
	r, err := b.Bytes()
	require.NoError(t, err)
	return r
}

// replaceSGXFixture parses the given certificate or CRL and puts it in place of the SGX fixture at the index.
func replaceSGXFixture(
	t testing.TB, der []byte, index int, crl bool,
) ([]*x509.Certificate, []*x509.RevocationList, error) {
	certificates, revocations := loadSGXFixtures(t)
	if crl {
		parsed, err := crypto.ParseRevocationLists([][]byte{der})
		if err != nil {
			return nil, nil, err
		}
		assert.Equal(t, der, parsed[0].Raw)
		revocations[index] = parsed[0]
		return certificates, revocations, nil
	}
	parsed, err := crypto.ParseCertificates([][]byte{der})
	if err != nil {
		return nil, nil, err
	}
	assert.Equal(t, der, parsed[0].Raw)
	certificates[index] = parsed[0]
	return certificates, revocations, nil
}

// checkUnusedBitsOutcome checks the outcome of the chain validation with the signature of the given fixture
// read as Java reads it, with the given number of unused bits cleared in its last byte.
func checkUnusedBitsOutcome(t testing.TB, err error, file string, last, unused byte) {
	switch {
	case file == "root-cert.bin": // Java hashes the original encoding.
		require.ErrorContains(t, err, "certificate chain must end at the Intel SGX Root CA")
	case last&(byte(0xff)>>(8-unused)) != 0: // Clearing the unused bits changed the signature.
		require.Error(t, err)
	default:
		require.NoError(t, err)
	}
}

func TestParseSignatureUnusedBitsJavaParity(t *testing.T) {
	// Java's DerValue.getBitString (BER allowed) accepts 1 to 7 unused bits in the signature, clears them and keeps
	// the bytes in place. Go's parsers shift the bytes right and reject unused bits that are not zero. The signature
	// is not signed, so its encoding can be changed in the Intel fixtures. With the unused bits cleared the
	// signature stays valid only if they were already zero in the original.
	ts := time.UnixMilli(sgxFixturesTimestamp)
	for _, test := range []struct {
		name  string
		file  string
		index int
		crl   bool
	}{
		{"leaf certificate", "sgx-cert.bin", 0, false},
		{"intermediate certificate", "platform-cert.bin", 1, false},
		{"root certificate", "root-cert.bin", 2, false},
		{"PCK CRL", "pckcrl", 1, true},
	} {
		original := readTestData(t, test.file)
		last := original[len(original)-1]
		for unused := byte(1); unused <= 7; unused++ {
			for _, set := range []bool{false, true} {
				name := fmt.Sprintf("%s with %d unused bits (set=%t)", test.name, unused, set)
				t.Run(name, func(t *testing.T) {
					certificates, revocations, err := replaceSGXFixture(t, withUnusedBits(t, original, unused, set),
						test.index, test.crl)
					require.NoError(t, err)
					_, err = crypto.LoadCertificate(certificates, revocations, ts)
					checkUnusedBitsOutcome(t, err, test.file, last, unused)
				})
			}
		}
		t.Run(test.name+" with 8 unused bits", func(t *testing.T) {
			_, _, err := replaceSGXFixture(t, withUnusedBits(t, original, 8, false), test.index, test.crl)
			require.Error(t, err)
		})
	}
}

func TestLoadCertificateRevocationDate(t *testing.T) {
	// As in Java PKIX, a listed certificate is revoked only if its revocation date is before the given time.
	// The leaf of the chain is revoked at the thisUpdate time of the PCK CRL, which is current 15 minutes earlier.
	certificates, revocations := loadCertificatesAndRevocations(t, "testdata/tdx-cert-chain-revoked.pem")
	revocationDate := time.Date(2026, time.January, 28, 7, 16, 48, 0, time.UTC)
	for _, test := range []struct {
		name string
		ts   time.Time
		err  string
	}{
		{"before revocation date", revocationDate.Add(-time.Minute), ""},
		{"at revocation date", revocationDate, ""},
		{"after revocation date", revocationDate.Add(time.Millisecond), "is revoked"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cert, err := crypto.LoadCertificate(certificates, revocations, test.ts)
			if test.err != "" {
				require.ErrorContains(t, err, test.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, certificates[0], cert)
		})
	}
}

func TestLoadCertificateForgedLeaf(t *testing.T) {
	// A leaf with the right issuer name and algorithm, but not signed by the Intel intermediate.
	certificates, revocations := loadSGXFixtures(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:       big.NewInt(1),
		Subject:            pkix.Name{CommonName: "Forged SGX PCK Certificate"},
		NotBefore:          time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:           time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC),
		SignatureAlgorithm: x509.ECDSAWithSHA256,
		ExtraExtensions: []pkix.Extension{
			{Id: asn1.ObjectIdentifier{1, 2, 840, 113741, 1, 13, 1}, Value: []byte{0x30, 0x00}}, // SGX extension.
		},
	}
	issuer := &x509.Certificate{Subject: certificates[0].Issuer, RawSubject: certificates[1].RawSubject}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, &key.PublicKey, key)
	require.NoError(t, err)
	forged, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	certificates[0] = forged
	_, err = crypto.LoadCertificate(certificates, revocations, time.UnixMilli(sgxFixturesTimestamp))
	require.ErrorContains(t, err, "certificate 0 is not signed by the next certificate in the chain")
}

func BenchmarkLoadCertificateOK(b *testing.B) {
	cs, rs := loadCertificatesAndRevocations(b, "testdata/tdx-cert-chain.pem")
	ts, err := time.Parse(time.DateTime, "2026-01-28 10:00:00")
	require.NoError(b, err)
	for b.Loop() {
		cert, ldErr := crypto.LoadCertificate(cs, rs, ts)
		require.NoError(b, ldErr)
		assert.Equal(b, "1172209109816287419860867609178890002503945525584", cert.SerialNumber.String())
	}
}

func BenchmarkLoadCertificateFail(b *testing.B) {
	cs, rs := loadCertificatesAndRevocations(b, "testdata/tdx-cert-chain-revoked.pem")
	ts, err := time.Parse(time.DateTime, "2026-01-28 10:00:00")
	require.NoError(b, err)
	for b.Loop() {
		_, err = crypto.LoadCertificate(cs, rs, ts)
		require.ErrorContains(b, err, "certificate 617541246249385134247112490868883435491767640079 is revoked")
	}
}

func loadCertificatesAndRevocations(
	t testing.TB, certificatesFilename string,
) ([]*x509.Certificate, []*x509.RevocationList) {
	cf, err := os.Open(certificatesFilename)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, cf.Close())
	}()
	certData := readPEMCertificates(t, cf)
	certificates, err := crypto.ParseCertificates(certData)
	require.NoError(t, err)

	rf, err := os.Open("testdata/tdx-crl.pem")
	require.NoError(t, err)
	defer func() {
		require.NoError(t, rf.Close())
	}()
	revocationData := readPEMRevocationLists(t, rf)
	revocations, err := crypto.ParseRevocationLists(revocationData)
	require.NoError(t, err)
	return certificates, revocations
}

func readPEMCertificates(t testing.TB, r io.Reader) [][]byte {
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	res := make([][]byte, 0)
	for len(data) > 0 {
		var b *pem.Block
		b, data = pem.Decode(data)
		require.NotEmpty(t, b)
		require.Equal(t, "CERTIFICATE", b.Type)
		res = append(res, b.Bytes)
	}
	return res
}

func readPEMRevocationLists(t testing.TB, r io.Reader) [][]byte {
	res := make([][]byte, 0)
	data, err := io.ReadAll(r)
	require.NoError(t, err)
	for len(data) > 0 {
		var b *pem.Block
		b, data = pem.Decode(data)
		require.NotEmpty(t, b)
		require.Equal(t, "X509 CRL", b.Type)
		res = append(res, b.Bytes)
	}
	return res
}

func readTestData(t testing.TB, name string) []byte {
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return data
}

// TestParseTrailingBytes pins how bytes after the outer SEQUENCE are handled today: a certificate is rejected
// and a CRL is accepted. Java's CertificateFactory ignores trailing bytes in both cases, so the certificate case
// is a known divergence recorded as an open decision in docs/plans/completed/20261215-01-ride-v9-function-fixes.md.
// Change these expectations only together with that decision.
func TestParseTrailingBytes(t *testing.T) {
	cert := readTestData(t, "root-cert.bin")
	_, err := crypto.ParseCertificates([][]byte{cert})
	require.NoError(t, err)
	_, err = crypto.ParseCertificates([][]byte{append(bytes.Clone(cert), 0x00)})
	assert.ErrorContains(t, err, "trailing data")

	crl := readTestData(t, "pckcrl")
	rls, err := crypto.ParseRevocationLists([][]byte{crl})
	require.NoError(t, err)
	trailing, err := crypto.ParseRevocationLists([][]byte{append(bytes.Clone(crl), 0x00)})
	require.NoError(t, err)
	assert.Equal(t, rls[0].RawTBSRevocationList, trailing[0].RawTBSRevocationList)
	assert.Equal(t, rls[0].Signature, trailing[0].Signature)
}
