package crypto

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

func ParseCertificates(data [][]byte) ([]*x509.Certificate, error) {
	r := make([]*x509.Certificate, 0, len(data))
	for _, d := range data {
		aligned, raw := normalizeSignedEnvelope(d)
		c, err := x509.ParseCertificate(aligned)
		if err != nil {
			return nil, fmt.Errorf("failed to parse certificates: %w", err)
		}
		if envErr := checkSignedEnvelope(d); envErr != nil {
			return nil, fmt.Errorf("failed to parse certificates: %w", envErr)
		}
		if raw != nil {
			c.Raw = raw // The pinned root hash is taken over the original encoding, as Java's getEncoded returns it.
		}
		r = append(r, c)
	}
	return r, nil
}

func ParseRevocationLists(data [][]byte) ([]*x509.RevocationList, error) {
	r := make([]*x509.RevocationList, 0, len(data))
	for _, d := range data {
		rl, err := parseRevocationList(d)
		if err != nil {
			return nil, fmt.Errorf("failed to parse revocation lists: %w", err)
		}
		r = append(r, rl)
	}
	return r, nil
}

// parseRevocationList parses a DER encoded CRL accepting the same inputs as Java's X509CRLImpl in the cases
// where x509.ParseRevocationList differs: a v1 CRL (without the version field) is accepted, and a CRL with
// an empty issuer name is rejected, and the outer signature algorithm identifier and the signature are read
// as Java reads them (see normalizeSignedEnvelope). A CRL that is never used for a revocation check still has
// to parse the same way on both nodes, because a parse failure rejects the whole chain.
func parseRevocationList(der []byte) (*x509.RevocationList, error) {
	aligned, alignedRaw := normalizeSignedEnvelope(der)
	rl, err := x509.ParseRevocationList(aligned)
	if err != nil {
		upgraded, raw, rawTBS, ok := addRevocationListVersion(aligned)
		if !ok {
			return nil, err
		}
		if rl, err = x509.ParseRevocationList(upgraded); err != nil {
			return nil, err
		}
		// The signature covers the original v1 encoding.
		rl.Raw, rl.RawTBSRevocationList = raw, rawTBS
	}
	if alignedRaw != nil {
		rl.Raw = alignedRaw
	}
	if envErr := checkSignedEnvelope(der); envErr != nil {
		return nil, envErr
	}
	if len(rl.Issuer.Names) == 0 {
		return nil, errors.New("empty issuer name in CRL")
	}
	return rl, nil
}

// checkSignedEnvelope checks the outer structure of a DER encoded certificate or CRL as Java's X509CertImpl
// and X509CRLImpl do. The outer SEQUENCE must hold exactly the signed part, the signature algorithm and
// the signature, and the signature algorithm must hold nothing after its parameters, which, if NULL, must be
// empty (AlgorithmId.parse). Go's parsers ignore such extra data. Since it is outside the signed part, it can be
// added to a genuine Intel certificate or CRL, so both nodes have to treat it the same way.
// Bytes after the outer SEQUENCE are not checked here.
func checkSignedEnvelope(der []byte) error {
	input := cryptobyte.String(der)
	var outer, algorithm cryptobyte.String
	if !input.ReadASN1(&outer, cryptobyteasn1.SEQUENCE) ||
		!outer.SkipASN1(cryptobyteasn1.SEQUENCE) ||
		!outer.ReadASN1(&algorithm, cryptobyteasn1.SEQUENCE) ||
		!outer.SkipASN1(cryptobyteasn1.BIT_STRING) {
		return errors.New("malformed signed data")
	}
	if !outer.Empty() {
		return errors.New("signed data overrun")
	}
	if !algorithm.SkipASN1(cryptobyteasn1.OBJECT_IDENTIFIER) {
		return errors.New("malformed signature algorithm identifier")
	}
	if algorithm.Empty() {
		return nil
	}
	var parameters cryptobyte.String
	var tag cryptobyteasn1.Tag
	if !algorithm.ReadAnyASN1(&parameters, &tag) {
		return errors.New("malformed signature algorithm parameters")
	}
	if tag == cryptobyteasn1.NULL && !parameters.Empty() {
		return errors.New("invalid NULL signature algorithm parameters")
	}
	if !algorithm.Empty() {
		return errors.New("signature algorithm identifier overrun")
	}
	return nil
}

// normalizeSignedEnvelope rewrites the unsigned parts of a DER encoded certificate or CRL that Java's
// X509CertImpl and X509CRLImpl read differently from Go's parsers, so that Go reads them as Java does:
//   - the outer signature algorithm identifier is made equal to the inner one, the copy in the signed part, if
//     the two are equal as Java's AlgorithmId compares them but are encoded differently. Go's parsers require
//     the two encodings to be identical, while Java treats empty NULL parameters as absent parameters
//     (AlgorithmId.parse) and so accepts, for example, an outer identifier with NULL parameters next to an inner
//     one without parameters. Any other difference is left to Go's parsers, which reject it as Java does;
//   - the signature BIT STRING is rewritten without unused bits. Java (DerValue.getBitString, BER allowed)
//     accepts 1 to 7 unused bits, clears them and keeps the bytes in place, while Go shifts the bytes right
//     (BitString.RightAlign), which changes the signature, and rejects unused bits that are not zero.
//
// Neither part is signed, so both can be changed in a genuine Intel certificate or CRL, and both nodes have to
// treat them the same way. It returns the normalized encoding and the original encoding of the outer SEQUENCE,
// or the input and nil if nothing has to be changed.
func normalizeSignedEnvelope(der []byte) ([]byte, []byte) {
	input := cryptobyte.String(der)
	var raw, outer, tbsElement, algorithm, signature cryptobyte.String
	if !input.ReadASN1Element(&raw, cryptobyteasn1.SEQUENCE) {
		return der, nil
	}
	outer = raw
	if !outer.ReadASN1(&outer, cryptobyteasn1.SEQUENCE) ||
		!outer.ReadASN1Element(&tbsElement, cryptobyteasn1.SEQUENCE) ||
		!outer.ReadASN1Element(&algorithm, cryptobyteasn1.SEQUENCE) ||
		!outer.ReadASN1Element(&signature, cryptobyteasn1.BIT_STRING) {
		return der, nil
	}
	alignedAlgorithm, algorithmChanged := alignSignatureAlgorithm(tbsElement, algorithm)
	normalizedSignature, signatureChanged := normalizeSignatureBits(signature)
	if !algorithmChanged && !signatureChanged {
		return der, nil
	}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(tbsElement)
		b.AddBytes(alignedAlgorithm)
		b.AddBytes(normalizedSignature)
		b.AddBytes(outer) // Data after the signature, which checkSignedEnvelope rejects.
	})
	b.AddBytes(input) // Data after the outer SEQUENCE.
	normalized, err := b.Bytes()
	if err != nil {
		return der, nil
	}
	return normalized, raw
}

// alignSignatureAlgorithm returns the inner signature algorithm identifier, taken from the encoded signed part
// of a certificate or CRL, if it is equal to the outer one as Java compares them but encoded differently.
// Otherwise, it returns the outer identifier unchanged and false.
func alignSignatureAlgorithm(tbsElement, outer []byte) ([]byte, bool) {
	// The inner identifier follows the optional version and the serial number of a certificate, or the optional
	// version of a CRL.
	var tbs, inner cryptobyte.String
	tbs = tbsElement
	if !tbs.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE) ||
		!tbs.SkipOptionalASN1(cryptobyteasn1.Tag(0).Constructed().ContextSpecific()) ||
		!tbs.SkipOptionalASN1(cryptobyteasn1.INTEGER) ||
		!tbs.ReadASN1Element(&inner, cryptobyteasn1.SEQUENCE) {
		return outer, false
	}
	if bytes.Equal(inner, outer) || !equalAlgorithmIdentifiers(inner, outer) {
		return outer, false
	}
	return inner, true
}

// normalizeSignatureBits returns the encoded signature BIT STRING without unused bits, holding the bytes that
// Java's DerValue.getBitString returns: the same bytes with the unused bits of the last one cleared.
// It returns the input unchanged and false if there are no unused bits or if Java rejects the BIT STRING
// (more than 7 unused bits, or more unused bits than bits), which Go's parsers reject as well.
func normalizeSignatureBits(element []byte) ([]byte, bool) {
	const maxUnusedBits = 7
	input := cryptobyte.String(element)
	var content cryptobyte.String
	if !input.ReadASN1(&content, cryptobyteasn1.BIT_STRING) || len(content) < 2 {
		return element, false
	}
	unused := content[0]
	if unused == 0 || unused > maxUnusedBits {
		return element, false
	}
	bits := bytes.Clone(content[1:])
	bits[len(bits)-1] &= ^byte(0) << unused
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.BIT_STRING, func(b *cryptobyte.Builder) {
		b.AddUint8(0)
		b.AddBytes(bits)
	})
	normalized, err := b.Bytes()
	if err != nil {
		return element, false
	}
	return normalized, true
}

// equalAlgorithmIdentifiers compares two DER encoded algorithm identifiers as Java's AlgorithmId.equals does
// after AlgorithmId.parse: the OIDs must be equal and the parameters must be either both absent, with empty NULL
// parameters taken as absent, or encoded identically.
func equalAlgorithmIdentifiers(a, b []byte) bool {
	oidA, paramsA, okA := splitAlgorithmIdentifier(a)
	oidB, paramsB, okB := splitAlgorithmIdentifier(b)
	return okA && okB && bytes.Equal(oidA, oidB) && bytes.Equal(paramsA, paramsB)
}

// splitAlgorithmIdentifier returns the OID and the encoded parameters of an algorithm identifier, with nil
// parameters if they are absent or empty NULL. It fails on the inputs that Java's AlgorithmId.parse rejects.
func splitAlgorithmIdentifier(der []byte) ([]byte, []byte, bool) {
	input := cryptobyte.String(der)
	var algorithm, oid, params, content cryptobyte.String
	if !input.ReadASN1(&algorithm, cryptobyteasn1.SEQUENCE) ||
		!algorithm.ReadASN1(&oid, cryptobyteasn1.OBJECT_IDENTIFIER) {
		return nil, nil, false
	}
	if algorithm.Empty() {
		return oid, nil, true
	}
	var tag cryptobyteasn1.Tag
	if !algorithm.ReadAnyASN1Element(&params, &tag) || !algorithm.Empty() {
		return nil, nil, false
	}
	if tag == cryptobyteasn1.NULL {
		if !params.ReadASN1(&content, cryptobyteasn1.NULL) || !content.Empty() {
			return nil, nil, false
		}
		return oid, nil, true
	}
	return oid, params, true
}

// addRevocationListVersion converts a v1 CRL into v2 by adding the version field, which is the only
// difference between their encodings. It also returns the original encodings of the CRL and of its TBS part.
// It returns false if the input is not a v1 CRL.
func addRevocationListVersion(der []byte) ([]byte, []byte, []byte, bool) {
	const v2 = 1 // Version v2 is encoded as 1.
	input := cryptobyte.String(der)
	var raw, crl, rawTBS, tbs cryptobyte.String
	if !input.ReadASN1Element(&raw, cryptobyteasn1.SEQUENCE) {
		return nil, nil, nil, false
	}
	crl = raw
	if !crl.ReadASN1(&crl, cryptobyteasn1.SEQUENCE) || !crl.ReadASN1Element(&rawTBS, cryptobyteasn1.SEQUENCE) {
		return nil, nil, nil, false
	}
	tbs = rawTBS
	if !tbs.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE) || tbs.PeekASN1Tag(cryptobyteasn1.INTEGER) {
		return nil, nil, nil, false
	}
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1Int64(v2)
			b.AddBytes(tbs)
		})
		b.AddBytes(crl) // The signature algorithm and the signature.
	})
	upgraded, err := b.Bytes()
	if err != nil {
		return nil, nil, nil, false
	}
	return upgraded, raw, rawTBS, true
}

// crlClockSkew is the tolerance applied to the validity dates of a CRL, as in the Java PKIX revocation checker
// (MAX_CLOCK_SKEW in sun.security.provider.certpath.RevocationChecker).
const crlClockSkew = 15 * time.Minute

// isRevocationListCurrent reports whether the CRL is valid at the given time. As in Java PKIX, a CRL without
// the next update date is never current, and the validity interval is extended by crlClockSkew on both sides.
func isRevocationListCurrent(rl *x509.RevocationList, ts time.Time) bool {
	if rl.NextUpdate.IsZero() {
		return false
	}
	return !rl.ThisUpdate.After(ts.Add(crlClockSkew)) && !rl.NextUpdate.Before(ts.Add(-crlClockSkew))
}

// checkRevocation checks the revocation status of the certificate using the CRLs of its issuer, as Java PKIX does.
// Only CRLs issued and signed by the issuer and current at the given time are taken into account; CRLs of other
// issuers are ignored. At least one such CRL is required and the certificate must not be listed in any of them.
func checkRevocation(
	cert, issuer *x509.Certificate, revocations []*x509.RevocationList, ts time.Time,
) error {
	covered := false
	for _, rl := range revocations {
		if !bytes.Equal(rl.RawIssuer, issuer.RawSubject) || !isRevocationListCurrent(rl, ts) {
			continue
		}
		if err := rl.CheckSignatureFrom(issuer); err != nil {
			continue
		}
		covered = true
		entry := findRevocationListEntry(rl, cert)
		if entry == nil {
			continue
		}
		if hasUnrecognizedCriticalExtension(entry.Extensions) {
			return fmt.Errorf("unrecognized critical extension in CRL entry of certificate %d", cert.SerialNumber)
		}
		// As in Java PKIX, the certificate is revoked only if the revocation date is before the given time.
		if entry.RevocationTime.Before(ts) {
			return fmt.Errorf("certificate %d is revoked", cert.SerialNumber)
		}
	}
	if !covered {
		return fmt.Errorf("could not determine revocation status of certificate %d", cert.SerialNumber)
	}
	return nil
}

// findRevocationListEntry returns the entry of the certificate in the CRL or nil if the certificate is not listed.
// Like Java's X509CRLImpl, which keeps the entries in a map by serial number, the last entry wins.
func findRevocationListEntry(rl *x509.RevocationList, cert *x509.Certificate) *x509.RevocationListEntry {
	var entry *x509.RevocationListEntry
	for i := range rl.RevokedCertificateEntries {
		re := &rl.RevokedCertificateEntries[i]
		if re.SerialNumber != nil && re.SerialNumber.Cmp(cert.SerialNumber) == 0 {
			entry = re
		}
	}
	return entry
}

// hasUnrecognizedCriticalExtension reports whether a CRL entry has a critical extension other than
// the reason code and the certificate issuer, the two that Java PKIX processes.
func hasUnrecognizedCriticalExtension(extensions []pkix.Extension) bool {
	var (
		reasonCode        = asn1.ObjectIdentifier{2, 5, 29, 21}
		certificateIssuer = asn1.ObjectIdentifier{2, 5, 29, 29}
	)
	for _, ext := range extensions {
		if ext.Critical && !ext.Id.Equal(reasonCode) && !ext.Id.Equal(certificateIssuer) {
			return true
		}
	}
	return false
}

// intelSGXRootCAHash is the SHA-256 of the DER encoding of the production Intel SGX Root CA certificate,
// the provisioning root published by Intel PCS for SGX and TDX. A certificate chain must end at this certificate.
// Replacing the pin is a consensus change.
func intelSGXRootCAHash() [sha256.Size]byte {
	return [sha256.Size]byte{
		0x44, 0xa0, 0x19, 0x6b, 0x2b, 0x99, 0xf8, 0x89, 0xb8, 0xe1, 0x49, 0xe9, 0x5b, 0x80, 0x7a, 0x35,
		0x0e, 0x74, 0x24, 0x96, 0x43, 0x99, 0xe8, 0x85, 0xa7, 0xcb, 0xb8, 0xcc, 0xfa, 0xb6, 0x74, 0xd3,
	}
}

// checkSGXChainPolicy checks that the chain ends at the pinned Intel SGX Root CA and that all certificates
// and revocation lists are signed with ECDSA with SHA-256. The order of checks follows the Scala implementation.
func checkSGXChainPolicy(certificates []*x509.Certificate, revocations []*x509.RevocationList) error {
	const minCertificates = 2
	if len(certificates) < minCertificates {
		return errors.New("certificate chain must contain at least two certificates")
	}
	root := certificates[len(certificates)-1]
	if root == nil || sha256.Sum256(root.Raw) != intelSGXRootCAHash() {
		return errors.New("certificate chain must end at the Intel SGX Root CA")
	}
	for _, c := range certificates {
		if c == nil || c.SignatureAlgorithm != x509.ECDSAWithSHA256 {
			return errors.New("certificate signatures must use ECDSA with SHA-256")
		}
	}
	for _, rl := range revocations {
		if rl == nil || rl.SignatureAlgorithm != x509.ECDSAWithSHA256 {
			return errors.New("CRL signatures must use ECDSA with SHA-256")
		}
	}
	return nil
}

// LoadCertificate validates the certificate chain (leaf first, Intel SGX Root CA last) against the revocation lists
// at the given time and returns the leaf certificate. The validation follows Java PKIX with the root as the trust
// anchor and the rest of the chain as the certification path, in the given order.
func LoadCertificate(
	certificates []*x509.Certificate, revocations []*x509.RevocationList, ts time.Time,
) (*x509.Certificate, error) {
	if err := checkSGXChainPolicy(certificates, revocations); err != nil {
		return nil, err
	}
	if len(revocations) != len(certificates)-1 {
		return nil, errors.New("number of revocation lists must be one less than number of certificates")
	}
	// Every certificate must be issued and signed by the next one in the chain.
	for i, cert := range certificates[:len(certificates)-1] {
		issuer := certificates[i+1]
		if !bytes.Equal(cert.RawIssuer, issuer.RawSubject) {
			return nil, fmt.Errorf("certificate %d is not issued by the next certificate in the chain", i)
		}
		if err := cert.CheckSignatureFrom(issuer); err != nil {
			return nil, fmt.Errorf("certificate %d is not signed by the next certificate in the chain: %w", i, err)
		}
	}
	// Verify validity periods and constraints of the chain.
	leaf := certificates[0]                   // Leaf is the first in the chain.
	root := certificates[len(certificates)-1] // Root is the last in the chain.
	roots := x509.NewCertPool()
	roots.AddCert(root)
	intermediates := x509.NewCertPool()
	for _, c := range certificates[1 : len(certificates)-1] {
		intermediates.AddCert(c)
	}
	opts := x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   ts,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny}, // Java PKIX does not check extended key usage.
	}
	if _, err := leaf.Verify(opts); err != nil {
		return nil, fmt.Errorf("failed to verify certificate chain: %w", err)
	}
	// Check the revocation status of every certificate except the trust anchor.
	for i, cert := range certificates[:len(certificates)-1] {
		if err := checkRevocation(cert, certificates[i+1], revocations, ts); err != nil {
			return nil, err
		}
	}
	if !hasExtension(leaf) {
		return nil, errors.New("certificate is missing SGX Extensions")
	}
	return leaf, nil
}

func hasExtension(cert *x509.Certificate) bool {
	const extensionOID = "1.2.840.113741.1.13.1" // SGX extension OID
	for _, ext := range cert.Extensions {
		if ext.Id.String() == extensionOID {
			return true
		}
	}
	return false
}

// CertificatePublicKeyToBytes extracts the public key from the provided X.509 certificate.
// Certificate must contain an ECDSA public key on the NIST P-256 curve.
func CertificatePublicKeyToBytes(cert *x509.Certificate) ([]byte, error) {
	switch pk := cert.PublicKey.(type) {
	case *ecdsa.PublicKey:
		if pk.Curve != elliptic.P256() {
			return nil, fmt.Errorf("unsupported curve %q, expected NIST P-256", pk.Curve.Params().Name)
		}
		// Bytes returns the uncompressed SEC 1, Version 2.0, Section 2.3.3 encoding: 0x04 || X || Y.
		b, err := pk.Bytes()
		if err != nil {
			return nil, fmt.Errorf("failed to encode public key: %w", err)
		}
		if len(b) != P256RawPubKeySize+1 {
			return nil, fmt.Errorf("unexpected public key encoding size %d", len(b))
		}
		return b[1:], nil // Drop the uncompressed point format identifier.
	default:
		return nil, fmt.Errorf("unsupported public key type %T", pk)
	}
}
