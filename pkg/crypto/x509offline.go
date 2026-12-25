package crypto

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"math/big"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// This file holds the certificate and CRL checks of the Ride V10 functions validateX509Crl and
// validateCertificateChainOffline, which follow Scala's P256Curve (validateCrl, checkedCrl, derCertificate).
// Unlike LoadCertificate, they do not pin a root and accept any P-256 chain, so every input is chosen by
// a script or a transaction sender and the checks must give the answers of the JDK. Known differences
// between Go's and Java's DER parsers remain; see the plan of these functions.

func oidExtensionKeyUsage() asn1.ObjectIdentifier       { return asn1.ObjectIdentifier{2, 5, 29, 15} }
func oidExtensionSubjectAltName() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, 17} }
func oidExtensionCRLNumber() asn1.ObjectIdentifier      { return asn1.ObjectIdentifier{2, 5, 29, 20} }
func oidExtensionDeltaCRLIndicator() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 5, 29, 27}
}
func oidExtensionIssuingDistributionPoint() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 5, 29, 28}
}

// isJavaKnownExtension reports whether Java's OIDMap knows the extension. A critical CRL extension of any other
// type makes X509CRLImpl.hasUnsupportedCriticalExtension return true.
func isJavaKnownExtension(oid string) bool {
	switch oid {
	case "2.5.29.14", // Subject key identifier.
		"2.5.29.15",             // Key usage.
		"2.5.29.16",             // Private key usage period.
		"2.5.29.17",             // Subject alternative name.
		"2.5.29.18",             // Issuer alternative name.
		"2.5.29.19",             // Basic constraints.
		"2.5.29.20",             // CRL number.
		"2.5.29.21",             // Reason code.
		"2.5.29.27",             // Delta CRL indicator.
		"2.5.29.28",             // Issuing distribution point.
		"2.5.29.29",             // Certificate issuer.
		"2.5.29.30",             // Name constraints.
		"2.5.29.31",             // CRL distribution points.
		"2.5.29.32",             // Certificate policies.
		"2.5.29.33",             // Policy mappings.
		"2.5.29.35",             // Authority key identifier.
		"2.5.29.36",             // Policy constraints.
		"2.5.29.37",             // Extended key usage.
		"2.5.29.46",             // Freshest CRL.
		"2.5.29.54",             // Inhibit any policy.
		"1.3.6.1.5.5.7.1.1",     // Authority information access.
		"1.3.6.1.5.5.7.1.11",    // Subject information access.
		"1.3.6.1.5.5.7.48.1.5",  // OCSP no check.
		"2.16.840.1.113730.1.1": // Netscape certificate type.
		return true
	default:
		return false
	}
}

// isSingleDERElement reports whether the input is exactly one DER element with a SEQUENCE tag. Java's
// CertificateFactory reads one element and Scala then requires that nothing is left and that the encoding of
// the result equals the input, which rejects PEM and trailing bytes.
func isSingleDERElement(der []byte) bool {
	input := cryptobyte.String(der)
	var element cryptobyte.String
	return input.ReadASN1Element(&element, cryptobyteasn1.SEQUENCE) && input.Empty()
}

// ParseDERCertificate parses exactly one DER encoded X.509 certificate, as Scala's P256Curve.derCertificate
// does. PEM, BER and trailing bytes are rejected; note that Java accepts BER inside the signed part, which Go's
// parser rejects (see "BER inside the signed part" in the plan's Known limits of parity). Besides Go's x509
// parser, it applies the checks of Java's X509CertInfo that Go does not make (see checkJavaCertificateStructure),
// and it reads a P-256 key and the fields after the key as Java does (see parseCertificateLikeJava).
func ParseDERCertificate(der []byte) (*x509.Certificate, error) {
	if !isSingleDERElement(der) {
		return nil, errors.New("expected one DER certificate")
	}
	cert, err := parseCertificateLikeJava(der)
	if err != nil {
		return nil, err
	}
	if sErr := checkJavaCertificateStructure(cert); sErr != nil {
		return nil, fmt.Errorf("failed to parse certificates: %w", sErr)
	}
	// A critical extension that Java's extension classes cannot parse makes Java's certificate parser fail.
	if _, eErr := parseJavaPathExtensions(cert); eErr != nil {
		return nil, fmt.Errorf("failed to parse certificates: %w", eErr)
	}
	for _, e := range cert.Extensions {
		if e.Critical && !javaBuildsKeyIDExtension(e) {
			return nil, fmt.Errorf("failed to parse certificates: invalid critical extension %s", e.Id)
		}
	}
	return cert, nil
}

// checkJavaCertificateStructure applies the checks of Java's X509CertInfo.parse and verifyCert that Go's
// parser does not make: names have no data after an attribute value; the issuer name is not empty; a v1
// certificate has a subject and nothing after its key; the fields after the key are elements as Java reads them
// with BER allowed; the unique identifiers are BIT STRINGs as Java reads them (see isJavaUniqueIdentity); a v2
// certificate has nothing after them; a v3 certificate with an empty subject and an extensions field has a
// critical, non-empty subject alternative name.
func checkJavaCertificateStructure(cert *x509.Certificate) error {
	issuer, err := parseX500Name(cert.RawIssuer)
	if err != nil {
		return fmt.Errorf("invalid issuer name: %w", err)
	}
	if issuer.isEmpty() {
		return errors.New("empty issuer DN not allowed in X509Certificates")
	}
	subject, err := parseX500Name(cert.RawSubject)
	if err != nil {
		return fmt.Errorf("invalid subject name: %w", err)
	}
	const v1, v3 = 1, 3
	if cert.Version == v1 && subject.isEmpty() {
		return errors.New("empty subject DN not allowed in v1 certificate")
	}
	parts, ok := splitCertificate(cert.Raw)
	if !ok {
		return errors.New("malformed certificate")
	}
	if len(parts.afterKey) == 0 {
		return nil
	}
	if cert.Version == v1 {
		return errors.New("no more data allowed for version 1 certificate")
	}
	_, tag, done, err := readJavaUniqueIDs(parts.afterKey)
	if err != nil || done {
		return err
	}
	if cert.Version != v3 {
		return errors.New("extensions not allowed in v2 certificate")
	}
	if subject.isEmpty() {
		hasExtensions := tag&javaConstructed != 0 && isJavaContextSpecific(tag, javaExtensionsTag)
		return checkSubjectAltNameOfEmptySubject(cert, hasExtensions)
	}
	return nil
}

// readJavaUniqueIDs reads the fields after the key of a v2 or v3 certificate as Java's X509CertInfo.parse does
// up to the extensions: the optional unique identifiers, an element with the context-specific tag number 1, then
// one with 2, in either form, and then one more element. It returns the length of the unique identifiers and the
// tag of that element, or true if the fields end after the unique identifiers, where Java stops parsing.
func readJavaUniqueIDs(afterKey []byte) (int, byte, bool, error) {
	rest := cryptobyte.String(afterKey)
	if rest.Empty() {
		return 0, 0, true, nil
	}
	tag, content, ok := readJavaBERElement(&rest)
	if !ok {
		return 0, 0, false, errors.New("malformed certificate")
	}
	n := 0
	for _, number := range []byte{javaIssuerUniqueIDTag, javaSubjectUniqueIDTag} {
		if !isJavaContextSpecific(tag, number) {
			continue
		}
		if !isJavaUniqueIdentity(content) {
			return 0, 0, false, errors.New("invalid unique identifier")
		}
		n = len(afterKey) - len(rest)
		if rest.Empty() {
			return n, 0, true, nil
		}
		if tag, content, ok = readJavaBERElement(&rest); !ok {
			return 0, 0, false, errors.New("malformed certificate")
		}
	}
	return n, tag, false, nil
}

const (
	javaIssuerUniqueIDTag  = 1
	javaSubjectUniqueIDTag = 2
	javaExtensionsTag      = 3
)

// isJavaContextSpecific is Java's DerValue.isContextSpecific(byte): the context-specific class and the tag
// number, in the primitive or the constructed form.
func isJavaContextSpecific(tag, number byte) bool {
	const classMask, contextSpecific = 0xc0, 0x80
	return tag&classMask == contextSpecific && tag&javaHighTagNumber == number
}

// isJavaUniqueIdentity reports whether Java's UniqueIdentity reads the content of a unique identifier with
// DerValue.getUnalignedBitString(true) and BER allowed: the unused-bits octet is present and at most 7, and there
// are at least as many bits. The values of the unused bits do not matter.
func isJavaUniqueIdentity(content []byte) bool {
	const maxUnusedBits, bitsPerByte = 7, 8
	if len(content) == 0 {
		return false
	}
	unused := int(content[0]) // Java reads a signed byte, so values above 127 are negative and rejected too.
	return unused <= maxUnusedBits && (len(content)-1)*bitsPerByte >= unused
}

// checkSubjectAltNameOfEmptySubject implements Java's X509CertInfo.verifyCert for a certificate with an empty
// subject: the extensions field must be present and hold a critical subject alternative name with at least
// one name.
func checkSubjectAltNameOfEmptySubject(cert *x509.Certificate, hasExtensions bool) error {
	if !hasExtensions {
		return errors.New("subject field is empty, and certificate has no extensions")
	}
	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(oidExtensionSubjectAltName()) {
			continue
		}
		value := cryptobyte.String(ext.Value)
		var names cryptobyte.String
		if !value.ReadASN1(&names, cryptobyteasn1.SEQUENCE) || names.Empty() {
			return errors.New("subject field is empty, and SubjectAlternativeName extension is empty")
		}
		if !ext.Critical {
			return errors.New("SubjectAlternativeName extension must be critical when subject field is empty")
		}
		return nil
	}
	return errors.New("subject field is empty, and SubjectAlternativeName extension is absent")
}

// parseDERRevocationList parses exactly one DER encoded CRL as Scala's checkedCrl does with Java's
// CertificateFactory. Besides parseRevocationList, it rejects trailing bytes, data after an attribute value of
// the issuer name and extensions of the CRL or of an entry that Java's CRLExtensions rejects (see
// checkJavaCRLExtensions), and it reads the dates as Java does (see readJavaCRLTimes): a date that Java rejects
// fails the parse, and a date that Go's parser may read differently is replaced in a parse copy, and the result
// holds the date as Java reads it and the original encodings. An issuer name that Go's parser rejects is
// replaced in the parse copy as well (see parseCopyName); the result then holds the original encoding in
// RawIssuer and an empty Issuer.
func parseDERRevocationList(der []byte) (*x509.RevocationList, error) {
	times, err := readJavaCRLTimes(der)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CRL: %w", err)
	}
	parsed := der
	if times.parseCopy != nil {
		parsed = times.parseCopy
	}
	rl, err := parseRevocationList(parsed)
	if err != nil {
		return nil, fmt.Errorf("failed to parse CRL: %w", err)
	}
	if times.parseCopy != nil {
		if len(rl.RevokedCertificateEntries) != len(times.revocationTimes) {
			return nil, errors.New("failed to parse CRL: unexpected number of entries") // The walks are the same.
		}
		if !bytes.Equal(rl.RawIssuer, times.rawIssuer) {
			rl.RawIssuer, rl.Issuer = times.rawIssuer, pkix.Name{}
		}
		rl.Raw, rl.RawTBSRevocationList = times.raw, times.rawTBS
		rl.ThisUpdate, rl.NextUpdate = times.thisUpdate, times.nextUpdate
		for i := range rl.RevokedCertificateEntries {
			rl.RevokedCertificateEntries[i].Raw = times.rawEntries[i]
			rl.RevokedCertificateEntries[i].RevocationTime = times.revocationTimes[i]
		}
	}
	if cErr := checkJavaRevocationList(rl, der); cErr != nil {
		return nil, cErr
	}
	return rl, nil
}

// checkJavaRevocationList applies the checks of parseDERRevocationList that Go's parser does not make to a
// parsed CRL with its original encoding der, which must be a single DER element.
func checkJavaRevocationList(rl *x509.RevocationList, der []byte) error {
	if _, nErr := parseX500Name(rl.RawIssuer); nErr != nil {
		return fmt.Errorf("failed to parse CRL: invalid issuer name: %w", nErr)
	}
	if eErr := checkJavaCRLExtensions(rl.Extensions); eErr != nil {
		return fmt.Errorf("failed to parse CRL: %w", eErr)
	}
	for i := range rl.RevokedCertificateEntries {
		if eErr := checkJavaCRLExtensions(rl.RevokedCertificateEntries[i].Extensions); eErr != nil {
			return fmt.Errorf("failed to parse CRL: CRL entry: %w", eErr)
		}
	}
	if _, iErr := revocationEntryIssuers(rl); iErr != nil {
		return fmt.Errorf("failed to parse CRL: %w", iErr)
	}
	if !isSingleDERElement(der) {
		return errors.New("expected one DER CRL")
	}
	return nil
}

// checkJavaCRLExtensions checks the extensions of a CRL or of a CRL entry as Java's CRLExtensions does: no
// duplicates, and every extension of a type that Java's OIDMap knows builds, critical or not. Gowaves builds the
// types that the PKIX checkers use and the authority (without its names) and subject key identifiers, and refuses a
// non-critical inhibit anyPolicy, as InhibitAnyPolicyExtension does; the values of the other known types are
// left to Go's parser (see the plan's Known limits of parity).
func checkJavaCRLExtensions(extensions []pkix.Extension) error {
	if hasDuplicateExtensions(extensions) {
		return errors.New("duplicate extensions not allowed")
	}
	for _, e := range extensions {
		if !javaBuildsCRLExtension(e) {
			return fmt.Errorf("invalid extension %s", e.Id)
		}
	}
	return nil
}

func javaBuildsCRLExtension(e pkix.Extension) bool {
	switch {
	case e.Id.Equal(oidExtensionInhibitAnyPolicy()) && !e.Critical:
		return false // Criticality cannot be false for InhibitAnyPolicy.
	default:
		var r javaPathExtensions
		return javaBuildsKeyIDExtension(e) && r.parse(e)
	}
}

func hasDuplicateExtensions(extensions []pkix.Extension) bool {
	seen := make(map[string]struct{}, len(extensions))
	for _, ext := range extensions {
		id := ext.Id.String()
		if _, ok := seen[id]; ok {
			return true
		}
		seen[id] = struct{}{}
	}
	return false
}

// revocationListHasNextUpdate reports whether the encoded TBS part of a CRL holds the optional nextUpdate field.
// Go's parser leaves RevocationList.NextUpdate zero if the field is absent, which a present date can equal.
func revocationListHasNextUpdate(rawTBS []byte) bool {
	tbs := cryptobyte.String(rawTBS)
	if !tbs.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE) ||
		!tbs.SkipOptionalASN1(cryptobyteasn1.INTEGER) || // Version.
		!tbs.SkipASN1(cryptobyteasn1.SEQUENCE) || // Signature algorithm.
		!tbs.SkipASN1(cryptobyteasn1.SEQUENCE) { // Issuer.
		return false
	}
	isTime := func() bool {
		return tbs.PeekASN1Tag(cryptobyteasn1.UTCTime) || tbs.PeekASN1Tag(cryptobyteasn1.GeneralizedTime)
	}
	var thisUpdate cryptobyte.String
	var tag cryptobyteasn1.Tag
	if !isTime() || !tbs.ReadAnyASN1(&thisUpdate, &tag) {
		return false
	}
	return isTime()
}

// IsP256Key reports whether the certificate holds an ECDSA key on NIST P-256, as Scala's isP256Key does: like
// Java, it does not require the point to be valid (see readJavaP256Key).
func IsP256Key(cert *x509.Certificate) bool {
	switch pk := cert.PublicKey.(type) {
	case *invalidP256Key:
		return true
	case *ecdsa.PublicKey:
		return pk.Curve == elliptic.P256()
	default:
		return false
	}
}

// hasExtensionID reports whether the extensions hold one with the given identifier.
func hasExtensionID(extensions []pkix.Extension, id asn1.ObjectIdentifier) bool {
	for _, ext := range extensions {
		if ext.Id.Equal(id) {
			return true
		}
	}
	return false
}

// allowsCRLSigning reports whether the certificate may sign CRLs as Scala checks it: the key usage extension is
// absent or has the cRLSign bit set.
func allowsCRLSigning(cert *x509.Certificate) bool {
	return !hasExtensionID(cert.Extensions, oidExtensionKeyUsage()) || cert.KeyUsage&x509.KeyUsageCRLSign != 0
}

// isFullUnscopedRevocationList reports whether the CRL is neither a delta CRL nor scoped by an issuing
// distribution point and has no critical extension unknown to Java.
func isFullUnscopedRevocationList(rl *x509.RevocationList) bool {
	for _, ext := range rl.Extensions {
		if ext.Id.Equal(oidExtensionDeltaCRLIndicator()) || ext.Id.Equal(oidExtensionIssuingDistributionPoint()) {
			return false
		}
		if ext.Critical && !isJavaKnownExtension(ext.Id.String()) {
			return false
		}
	}
	return true
}

// revocationListNumber returns the value of the CRL number extension. As Scala reads it with BouncyCastle's
// ASN1Integer, the value must be exactly one DER INTEGER.
func revocationListNumber(rl *x509.RevocationList) (*big.Int, error) {
	for _, ext := range rl.Extensions {
		if !ext.Id.Equal(oidExtensionCRLNumber()) {
			continue
		}
		value := cryptobyte.String(ext.Value)
		number := new(big.Int)
		if !value.ReadASN1Integer(number) || !value.Empty() {
			return nil, errors.New("malformed CRL Number")
		}
		return number, nil
	}
	return nil, errors.New("CRL has no CRL Number")
}

// CRLValidity holds the values that validateX509Crl returns for a valid CRL.
type CRLValidity struct {
	Number     *big.Int // The CRL number.
	NextUpdate int64    // The nextUpdate time in milliseconds since the epoch.
	ThisUpdate int64    // The thisUpdate time in milliseconds since the epoch.
}

// ValidateCRL checks a DER encoded CRL against the DER encoded certificate of its issuer at the given time in
// milliseconds, as Scala's P256Curve.validateCrl does, and returns its number and validity window.
func ValidateCRL(crlDER, issuerDER []byte, timestampMillis int64) (CRLValidity, error) {
	issuer, err := ParseDERCertificate(issuerDER)
	if err != nil {
		return CRLValidity{}, fmt.Errorf("CRL validation failed: %w", err)
	}
	_, v, err := checkedCRL(crlDER, issuer, timestampMillis)
	if err != nil {
		return CRLValidity{}, err
	}
	return v, nil
}

// checkedCRL parses and checks a CRL issued by the given certificate, in the order of Scala's checkedCrl.
// The validity window is inclusive at both ends and compared in milliseconds.
func checkedCRL(
	crlDER []byte, issuer *x509.Certificate, timestampMillis int64,
) (*x509.RevocationList, CRLValidity, error) {
	rl, err := parseDERRevocationList(crlDER)
	if err != nil {
		return nil, CRLValidity{}, err
	}
	if !EqualX500Names(rl.RawIssuer, issuer.RawSubject) {
		return nil, CRLValidity{}, errors.New("CRL issuer does not match the certificate")
	}
	if !allowsCRLSigning(issuer) {
		return nil, CRLValidity{}, errors.New("certificate does not allow CRL signing")
	}
	if !isFullUnscopedRevocationList(rl) {
		return nil, CRLValidity{}, errors.New("expected a full, unscoped CRL")
	}
	if rl.SignatureAlgorithm != x509.ECDSAWithSHA256 {
		return nil, CRLValidity{}, errors.New("expected an ECDSA-SHA256 CRL signature")
	}
	if !IsP256Key(issuer) {
		return nil, CRLValidity{}, errors.New("expected a P-256 issuer key")
	}
	if !revocationListHasNextUpdate(rl.RawTBSRevocationList) {
		return nil, CRLValidity{}, errors.New("CRL has no nextUpdate")
	}
	thisUpdate, nextUpdate := rl.ThisUpdate.UnixMilli(), rl.NextUpdate.UnixMilli()
	if thisUpdate > timestampMillis || timestampMillis > nextUpdate {
		return nil, CRLValidity{}, errors.New("CRL is outside its validity window")
	}
	number, err := revocationListNumber(rl)
	if err != nil {
		return nil, CRLValidity{}, err
	}
	const maxCRLNumberBits = 160
	if number.Sign() < 0 || number.BitLen() > maxCRLNumberBits {
		return nil, CRLValidity{}, errors.New("invalid CRL Number")
	}
	if sErr := issuer.CheckSignature(x509.ECDSAWithSHA256, rl.RawTBSRevocationList, rl.Signature); sErr != nil {
		return nil, CRLValidity{}, fmt.Errorf("CRL validation failed: %w", sErr)
	}
	return rl, CRLValidity{Number: number, NextUpdate: nextUpdate, ThisUpdate: thisUpdate}, nil
}
