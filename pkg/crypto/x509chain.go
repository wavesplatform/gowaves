package crypto

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

// This file holds the Ride V10 function validateCertificateChainOffline, which follows Scala's
// P256Curve.validateCertChainOffline. Scala checks the CRLs itself and then runs Java's PKIX CertPathValidator
// with revocation off, the last certificate as the trust anchor and the rest as the path. The path rules below
// are a port of the JDK 21 checkers (sun.security.provider.certpath: UntrustedChecker, KeyChecker,
// ConstraintsChecker, PolicyChecker and BasicChecker; AlgorithmChecker rejects nothing a P-256 chain can hold)
// with the default PKIXParameters. Name constraints are not evaluated; see the plan of these functions.

// MaxOfflineChainCertificates is the largest number of certificates that ValidateCertificateChainOffline accepts.
const MaxOfflineChainCertificates = 5

const (
	maxOfflineCertificateSize = 4096
	maxOfflineCRLSize         = 32768
	p256CoordinateSize        = 32
)

func oidExtensionAuthorityKeyID() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, 35} }
func oidExtensionSubjectKeyID() asn1.ObjectIdentifier   { return asn1.ObjectIdentifier{2, 5, 29, 14} }
func oidExtensionAuthorityInfoAccess() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 1}
}
func oidExtensionCertificateIssuer() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 5, 29, 29}
}
func oidExtensionBasicConstraintsID() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 5, 29, 19}
}
func oidExtensionCertificatePolicies() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 5, 29, 32}
}
func oidExtensionPolicyMappings() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, 33} }
func oidExtensionPolicyConstraints() asn1.ObjectIdentifier {
	return asn1.ObjectIdentifier{2, 5, 29, 36}
}
func oidExtensionInhibitAnyPolicy() asn1.ObjectIdentifier { return asn1.ObjectIdentifier{2, 5, 29, 54} }

// anyPolicyOID is the identifier of anyPolicy (RFC 5280, 4.2.1.4).
const anyPolicyOID = "2.5.29.32.0"

// isPathCheckedExtension reports whether one of the PKIX checkers processes a critical extension of this type.
// Any other critical extension of a certificate in the path makes Java reject it; the trust anchor is not checked.
func isPathCheckedExtension(oid string) bool {
	switch oid {
	case "2.5.29.15", "2.5.29.37", "2.5.29.17", // KeyChecker: key usage, extended key usage, subject alt name.
		"2.5.29.19", "2.5.29.30", // ConstraintsChecker: basic constraints, name constraints.
		"2.5.29.32", "2.5.29.33", "2.5.29.36", "2.5.29.54": // PolicyChecker.
		return true
	default:
		return false
	}
}

// javaBlockedCertificateFingerprints returns the SHA-256 fingerprints listed in lib/security/blocked.certs of
// Temurin 21.0.13, the JDK of the Scala node image, in the file's order.
func javaBlockedCertificateFingerprints() []string {
	return []string{
		"03DB9E5E79FE6117177F81C11595AF598CB176AF766290DBCEB2C318B32E39A2",
		"08C396C006A21055D00826A5781A5CCFCE2C8D053AB3C197637A4A7A5BB9A650",
		"14E6D2764A4B06701C6CBC376A253775F79C782FBCB6C0EE6F99DE4BA1024ADD",
		"1C5E6985ACC09221DBD1A4B7BBC6D3A8C3F8540D19F20763A9537FDD42B4FFE7",
		"1F6BF8A3F2399AF7FD04516C2719C566CBAD51F412738F66D0457E1E6BDE6F2D",
		"2A464E4113141352C7962FBD1706ED4B88533EF24D7BBA6CCC5D797FD202F1C4",
		"31C8FD37DB9B56E708B03D1F01848B068C6DA66F36FB5D82C008C6040FA3E133",
		"3946901F46B0071E90D78279E82FABABCA177231A704BE72C5B0E8918566EA66",
		"3E11CF90719F6FB44D94EAC9A156B89BEBE7B8598F28EC58913F2BFCAF91D0C0",
		"423279423B9FC8CB06F1BB7C3B247522B948D5F18939F378ECC901126DE40BFB",
		"450F1B421BB05C8609854884559C323319619E8B06B001EA2DCBB74A23AA3BE2",
		"4CBBF8256BC9888A8007B2F386940A2E394378B0D903CBB3863C5A6394B889CE",
		"4FEE0163686ECBD65DB968E7494F55D84B25486D438E9DE558D629D28CD4D176",
		"535D04DFCE027C70BD5F8A9E0AD4F218E9AFDCF5BBCF9B6DE0D81E148E2E3172",
		"568FAF38D9F155F624838E2181B1CEB4D8459305EE652B0F810C97C3611BFE19",
		"585CFE6B7436CBD4E732763A2137D7F49599BA9B1790E688FCEC799C58EB84A6",
		"5E83124D68D24E8E177E306DF643D5EA99C5A94D6FC34B072F7544A1CABB7C7B",
		"71CB00749B9130FB2707A2664BFF958D0FCC8E161D9674C7450BA0FC2BEAF9D3",
		"76A45A496031E4DD2D7ED23E8F6FF97DBDEA980BAAC8B0BA94D7EDB551348645",
		"8A1BD21661C60015065212CC98B1ABB50DFD14C872A208E66BAE890F25C448AF",
		"9ED8F9B0E8E42A1656B8E1DD18F42BA42DC06FE52686173BA2FC70E756F207DC",
		"9FADCE80D62A959F9930D748488C1E22E821F4E1E4A43584B848C2FC11E04D77",
		"A686FEE577C88AB664D0787ECDFFF035F4806F3DE418DC9E4D516324FFF02083",
		"A90132CEA1D4F7185E4F688EFFD16F6AC14DFD78356A807599A5DABBEEF3333E",
		"B8686723E415534BC0DBD16326F9486F85B0B0799BF6639334E61DAAE67F36CD",
		"C0D1F42B9F4BF7ACC045B7BB5D4805E10737F67B6310CE505248D543D0D5FE07",
		"D0156949F1381943442C6974E9B5B49EF441BB799EF20477B90A89C3F33620CE",
		"D151962D954970501C60079258EBCFA38502E0A9F03CD640322B08C0A3117FE5",
		"D24566BF315F4E597D6E381C87119FB4198F5E9E2607F5F4AB362EF7E2E7672F",
		"D3A936E1A7775A45217C8296A1F22AC5631DCDEC45594099E78EEEBBEDCBA967",
		"D6CEAE5D9E047FAF7D797858D229AC991AD44316D1E2A37A21926D763153593A",
		"DF21016B00FC54F9FE3BC8B039911BB216E9162FAD2FD14D990AB96E951B49BE",
		"E0E740E4B0F8B3548181FF75B5372FAF4C70B99EC995D694ED0FB91B03FF8D21",
		"EC30C9C3065A06BB07DC5B1C6B497F370C1CA65C0F30C08E042BA6BCECC78F2C",
		"F5B6F88F75D391A4B1EB336F9E201239FB6B1377DB8CFA7B84736216E5AFFFD7",
		"FBB12938ABD86C125796EDF4162D291028890A7D6C0C1CCA75FD4B95EBFA7A1A",
		"FC02FD48DB92D4DCE6F11679D38354CF750CFC7F584A520EB90BDE80E241F2BD",
		"FDEDB5BDFCB67411513A61AEE5CB5B5D7C52AF06028EFC996CC1B05B1D6CEA2B",
	}
}

// isJavaBlockedCertificate reports whether the certificate is listed in lib/security/blocked.certs of Temurin
// 21.0.13 by its SHA-256 fingerprint. Java's UntrustedChecker rejects these certificates as trust anchors and in
// the path.
func isJavaBlockedCertificate(cert *x509.Certificate) bool {
	return isJavaBlockedFingerprint(sha256.Sum256(cert.Raw))
}

func isJavaBlockedFingerprint(fp [sha256.Size]byte) bool {
	return slices.Contains(javaBlockedCertificateFingerprints(), strings.ToUpper(hex.EncodeToString(fp[:])))
}

// ValidateCertificateChainOffline checks a certificate chain, leaf first and trust anchor last, with the CRL at
// index i issued by the certificate at index i+1 for the certificate at index i, at the given time in
// milliseconds, as Scala's P256Curve.validateCertChainOffline does. It returns the leaf's P-256 key as the
// 64 bytes X || Y. A chain of one certificate is parsed as ParseDERCertificate parses it and must hold a P-256
// key; the only other check is the JDK's blocked certificate list, with no date, CA or signature check.
func ValidateCertificateChainOffline(certs, crls [][]byte, timestampMillis int64) ([]byte, error) {
	return validateCertificateChainOffline(certs, crls, timestampMillis, isJavaBlockedCertificate)
}

func validateCertificateChainOffline(
	certs, crls [][]byte, timestampMillis int64, blocked func(*x509.Certificate) bool,
) ([]byte, error) {
	if err := checkOfflineChainSizes(certs, crls); err != nil {
		return nil, err
	}
	parsed := make([]*x509.Certificate, len(certs))
	for i, der := range certs {
		cert, err := ParseDERCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("offline certificate chain validation failed: %w", err)
		}
		parsed[i] = cert
	}
	for _, cert := range parsed {
		if !IsP256Key(cert) {
			return nil, errors.New("expected P-256 certificate keys")
		}
	}
	for i := range crls {
		cert, issuer := parsed[i], parsed[i+1]
		rl, _, err := checkedCRL(crls[i], issuer, timestampMillis)
		if err != nil {
			return nil, err
		}
		entry, err := revokedCertificateEntry(rl, cert)
		if err != nil {
			return nil, fmt.Errorf("offline certificate chain validation failed: %w", err)
		}
		if entry != nil && entry.RevocationTime.UnixMilli() <= timestampMillis {
			return nil, errors.New("certificate is revoked")
		}
	}
	last := len(parsed) - 1
	path := slices.Clone(parsed[:last])
	slices.Reverse(path)
	v := javaPathValidator{timestampMillis: timestampMillis, blocked: blocked}
	if err := v.validate(parsed[last], path); err != nil {
		return nil, fmt.Errorf("offline certificate chain validation failed: %w", err)
	}
	return p256PublicKeyBytes(parsed[0]), nil
}

func checkOfflineChainSizes(certs, crls [][]byte) error {
	if len(certs) == 0 || len(certs) > MaxOfflineChainCertificates || len(certs) != len(crls)+1 {
		return errors.New("invalid certificate chain or CRL input sizes")
	}
	for _, c := range certs {
		if len(c) > maxOfflineCertificateSize {
			return errors.New("invalid certificate chain or CRL input sizes")
		}
	}
	for _, c := range crls {
		if len(c) > maxOfflineCRLSize {
			return errors.New("invalid certificate chain or CRL input sizes")
		}
	}
	return nil
}

// p256PublicKeyBytes returns the coordinates of the certificate's P-256 key, each padded to 32 bytes, as Scala's
// publicKeyToBytes does. The key may be one Java accepts that is not a valid point (see readJavaP256Key).
func p256PublicKeyBytes(cert *x509.Certificate) []byte {
	switch pk := cert.PublicKey.(type) {
	case *invalidP256Key:
		return bytes.Clone(pk.xy)
	case *ecdsa.PublicKey:
		raw, err := pk.Bytes() // Uncompressed point: 0x04 || X || Y.
		if err != nil || len(raw) != 1+2*p256CoordinateSize {
			return nil
		}
		return raw[1:]
	default:
		return nil
	}
}

// revokedCertificateEntry finds the CRL entry of the certificate as JDK 21's X509CRLImpl.getRevokedCertificate
// does. An entry belongs to the issuer named by its CertificateIssuer extension, or else to the issuer of the
// previous entry, starting with the CRL issuer. Java keeps the entries in a TreeMap ordered by the toString form
// of the issuer name and by the serial number, so the names must print the same (a difference in letter case
// that X500Principal.equals ignores is enough to miss the entry), and the last of equal keys wins.
func revokedCertificateEntry(rl *x509.RevocationList, cert *x509.Certificate) (*x509.RevocationListEntry, error) {
	issuers, err := revocationEntryIssuers(rl)
	if err != nil {
		return nil, err
	}
	certIssuer, err := javaX500String(cert.RawIssuer)
	if err != nil {
		return nil, err
	}
	var (
		found       *x509.RevocationListEntry
		printed     []byte // The last printed issuer. Most entries share it, and printing a name is slow.
		entryIssuer []uint16
	)
	for i := range rl.RevokedCertificateEntries {
		entry := &rl.RevokedCertificateEntries[i]
		if entry.SerialNumber.Cmp(cert.SerialNumber) != 0 {
			continue
		}
		if !bytes.Equal(printed, issuers[i]) {
			if entryIssuer, err = javaX500String(issuers[i]); err != nil {
				return nil, err
			}
			printed = issuers[i]
		}
		if slices.Equal(entryIssuer, certIssuer) {
			found = entry
		}
	}
	return found, nil
}

// revocationEntryIssuers returns the encoded certificate issuer name of each CRL entry. JDK 21 takes the first
// name of a CertificateIssuer extension and fails to parse the CRL if it is not a directory name.
func revocationEntryIssuers(rl *x509.RevocationList) ([][]byte, error) {
	issuers := make([][]byte, len(rl.RevokedCertificateEntries))
	current := rl.RawIssuer
	for i := range rl.RevokedCertificateEntries {
		for _, ext := range rl.RevokedCertificateEntries[i].Extensions {
			if !ext.Id.Equal(oidExtensionCertificateIssuer()) {
				continue
			}
			name, err := certificateIssuerName(ext.Value)
			if err != nil {
				return nil, err
			}
			current = name
		}
		issuers[i] = current
	}
	return issuers, nil
}

// certificateIssuerName returns the encoded name of the first general name of a CertificateIssuer extension,
// which must be a directory name.
func certificateIssuerName(value []byte) ([]byte, error) {
	const directoryNameTag = 4
	input := cryptobyte.String(value)
	var names, directoryName, name cryptobyte.String
	if !input.ReadASN1(&names, cryptobyteasn1.SEQUENCE) || !input.Empty() ||
		!names.ReadASN1(&directoryName, cryptobyteasn1.Tag(directoryNameTag).Constructed().ContextSpecific()) ||
		!directoryName.ReadASN1Element(&name, cryptobyteasn1.SEQUENCE) {
		return nil, errors.New("CertificateIssuer field does not contain an X.500 DN")
	}
	if _, err := parseX500Name(name); err != nil {
		return nil, fmt.Errorf("invalid CertificateIssuer name: %w", err)
	}
	return name, nil
}

// javaPathValidator validates a path as Java's PKIXCertPathValidator does with revocation off and the default
// PKIXParameters. Only the name and key of the trust anchor are used, except that a blocked anchor is rejected.
type javaPathValidator struct {
	timestampMillis int64
	blocked         func(*x509.Certificate) bool
	pathLen         int
	maxPathLength   int
	policies        *javaPolicyChecker
	prevKey         any
	prevSubject     []byte
}

// validate checks the path, ordered from the certificate issued by the anchor to the leaf.
func (v *javaPathValidator) validate(anchor *x509.Certificate, path []*x509.Certificate) error {
	if v.blocked(anchor) {
		return errors.New("trust anchor is untrusted")
	}
	if len(path) == 0 {
		return nil
	}
	if !anchorMatchesFirstCertificate(anchor, path[0]) {
		return errors.New("path does not chain with any of the trust anchors")
	}
	v.pathLen = len(path)
	v.maxPathLength = len(path)
	v.policies = newJavaPolicyChecker(len(path))
	v.prevKey, v.prevSubject = anchor.PublicKey, anchor.RawSubject
	for i, cert := range path {
		if err := v.check(cert, i+1); err != nil {
			return err
		}
	}
	return nil
}

// check runs the checkers on the certificate at the given 1-based index in the order of PKIXCertPathValidator:
// UntrustedChecker, KeyChecker, ConstraintsChecker, PolicyChecker, BasicChecker, then the remaining critical
// extensions.
func (v *javaPathValidator) check(cert *x509.Certificate, index int) error {
	final := index == v.pathLen
	ext, err := parseJavaPathExtensions(cert)
	if err != nil {
		return err
	}
	if v.blocked(cert) {
		return errors.New("certificate is untrusted")
	}
	selfIssued := EqualX500Names(cert.RawSubject, cert.RawIssuer)
	if !final {
		if hasExtensionID(cert.Extensions, oidExtensionKeyUsage()) && cert.KeyUsage&x509.KeyUsageCertSign == 0 {
			return errors.New("CA key usage check failed: keyCertSign bit is not set")
		}
		if v.maxPathLength, err = checkJavaBasicConstraints(cert, ext, index, selfIssued, v.maxPathLength); err != nil {
			return err
		}
	}
	if pErr := v.policies.check(ext, selfIssued, final); pErr != nil {
		return pErr
	}
	if cert.NotBefore.UnixMilli() > v.timestampMillis || cert.NotAfter.UnixMilli() < v.timestampMillis {
		return errors.New("validity check failed")
	}
	if !EqualX500Names(cert.RawIssuer, v.prevSubject) {
		return errors.New("subject/issuer name chaining check failed")
	}
	if sErr := verifyJavaCertificateSignature(cert, v.prevKey); sErr != nil {
		return sErr
	}
	for _, e := range cert.Extensions {
		if e.Critical && !isPathCheckedExtension(e.Id.String()) {
			return errors.New("unrecognized critical extension(s)")
		}
	}
	v.prevKey, v.prevSubject = cert.PublicKey, cert.RawSubject
	return nil
}

// anchorMatchesFirstCertificate implements the AdaptableX509CertSelector that PKIXCertPathValidator uses to pick
// the trust anchor: the anchor's subject equals the issuer of the first certificate; if that certificate's
// authority key identifier holds a key identifier and the anchor has a subject key identifier extension, the two
// are equal; if it holds a serial number and the anchor is a v3 certificate, the serial numbers are equal.
func anchorMatchesFirstCertificate(anchor, first *x509.Certificate) bool {
	if !EqualX500Names(first.RawIssuer, anchor.RawSubject) {
		return false
	}
	aki, ok := parseJavaAuthorityKeyID(first)
	if !ok {
		return true
	}
	if aki.keyID != nil {
		for _, e := range anchor.Extensions {
			if e.Id.Equal(oidExtensionSubjectKeyID()) && !bytes.Equal(e.Value, aki.keyID) {
				return false
			}
		}
	}
	const v3 = 3
	if aki.serial != nil && anchor.Version >= v3 && aki.serial.Cmp(anchor.SerialNumber) != 0 {
		return false
	}
	return true
}

type javaAuthorityKeyID struct {
	keyID  []byte   // The DER encoded OCTET STRING of the key identifier, as Java compares it.
	serial *big.Int // The authority certificate serial number.
}

// parseJavaAuthorityKeyID parses the authority key identifier extension of a certificate (see
// parseJavaAuthorityKeyIDValue). It reports false if the extension is absent or Java could not parse it, which
// leaves the selector without these criteria.
func parseJavaAuthorityKeyID(cert *x509.Certificate) (javaAuthorityKeyID, bool) {
	for _, e := range cert.Extensions {
		if e.Id.Equal(oidExtensionAuthorityKeyID()) {
			return parseJavaAuthorityKeyIDValue(e.Value)
		}
	}
	return javaAuthorityKeyID{}, false
}

// parseJavaAuthorityKeyIDValue parses the value of an authority key identifier extension as Java's
// AuthorityKeyIdentifierExtension does: fields in any order, each at most once, read with BER allowed. The
// authorityCertIssuer names are not parsed (see the plan's Known limits of parity).
func parseJavaAuthorityKeyIDValue(value []byte) (javaAuthorityKeyID, bool) {
	input := cryptobyte.String(value)
	tag, seq, ok := readJavaBERElement(&input)
	if !ok || tag != javaTagSequence || !input.Empty() {
		return javaAuthorityKeyID{}, false
	}
	var r javaAuthorityKeyID
	var hasNames bool
	for !seq.Empty() {
		fieldTag, field, fieldOK := readJavaBERElement(&seq)
		if !fieldOK || !r.setField(fieldTag, field, &hasNames) {
			return javaAuthorityKeyID{}, false
		}
	}
	return r, true
}

// setField stores a field of the authority key identifier. It reports false for a repeated or unknown field.
func (r *javaAuthorityKeyID) setField(tag byte, field []byte, hasNames *bool) bool {
	const (
		keyIDTag  = 0x80 // [0] IMPLICIT OCTET STRING.
		namesTag  = 0xa1 // [1] IMPLICIT GeneralNames, constructed.
		serialTag = 0x82 // [2] IMPLICIT INTEGER.
	)
	switch {
	case tag == keyIDTag && r.keyID == nil:
		var b cryptobyte.Builder
		b.AddASN1OctetString(field)
		r.keyID = b.BytesOrPanic()
		return true
	case tag == namesTag && !*hasNames:
		*hasNames = true
		return true
	case tag == serialTag && r.serial == nil:
		serial, ok := readJavaBERInteger(field)
		r.serial = serial
		return ok
	default:
		return false
	}
}

// javaBuildsKeyIDExtension reports whether Java's extension classes build an authority or subject key identifier
// extension, and true for an extension of any other type. Go's parser reads these extensions only loosely, and
// not at all in a CRL or, in a certificate, once their critical flag is cleared (see withoutGoRefusedCriticality).
// The authority key identifier names are not parsed (see the plan's Known limits of parity).
func javaBuildsKeyIDExtension(e pkix.Extension) bool {
	switch {
	case e.Id.Equal(oidExtensionAuthorityKeyID()):
		_, ok := parseJavaAuthorityKeyIDValue(e.Value)
		return ok
	case e.Id.Equal(oidExtensionSubjectKeyID()):
		return parseJavaSubjectKeyID(e.Value)
	default:
		return true
	}
}

// parseJavaSubjectKeyID reports whether Java's SubjectKeyIdentifierExtension parses the value: exactly one
// element, read with BER allowed, that DerValue.getOctetString reads (see isJavaOctetString).
func parseJavaSubjectKeyID(value []byte) bool {
	input := cryptobyte.String(value)
	tag, content, ok := readJavaBERElement(&input)
	return ok && input.Empty() && isJavaOctetString(tag, content, 0)
}

// isJavaOctetString reports whether DerValue.getOctetString reads an element with the given tag and content: a
// primitive OCTET STRING, or a constructed element of any class with tag number 4 whose content is a sequence of
// such elements, nested at most 30 levels deep (MAX_CONSTRUCTED_NEST).
func isJavaOctetString(tag byte, content cryptobyte.String, depth int) bool {
	const (
		maxNest        = 30
		tagNumberMask  = 0x1f
		tagOctetString = 0x04
	)
	depth++
	if depth > maxNest {
		return false
	}
	constructed := tag&javaConstructed != 0
	if tag != tagOctetString && (!constructed || tag&tagNumberMask != tagOctetString) {
		return false
	}
	if !constructed {
		return true
	}
	for !content.Empty() {
		t, c, ok := readJavaBERElement(&content)
		if !ok || !isJavaOctetString(t, c, depth) {
			return false
		}
	}
	return true
}

// checkJavaBasicConstraints implements ConstraintsChecker.checkBasicConstraints for an intermediate certificate
// and returns the new maximum path length. A v1 or v2 certificate is a CA only if it is self-issued and issued
// by the anchor.
func checkJavaBasicConstraints(
	cert *x509.Certificate, ext javaPathExtensions, index int, selfIssued bool, maxPathLength int,
) (int, error) {
	pathLenConstraint := -1
	const v3 = 3
	if cert.Version < v3 {
		if index == 1 && selfIssued {
			pathLenConstraint = math.MaxInt32
		}
	} else {
		pathLenConstraint = ext.basicConstraints
	}
	if pathLenConstraint == -1 {
		return 0, errors.New("basic constraints check failed: this is not a CA certificate")
	}
	if !selfIssued {
		if maxPathLength <= 0 {
			return 0, errors.New("basic constraints check failed: pathLenConstraint violated")
		}
		maxPathLength--
	}
	if pathLenConstraint < maxPathLength {
		maxPathLength = pathLenConstraint
	}
	return maxPathLength, nil
}

// javaSignatureHash maps the ECDSA signature algorithms that Conscrypt, Scala's signature provider, implements
// to their hash functions.
func javaSignatureHash(oid asn1.ObjectIdentifier) (crypto.Hash, bool) {
	switch oid.String() {
	case "1.2.840.10045.4.1":
		return crypto.SHA1, true
	case "1.2.840.10045.4.3.1":
		return crypto.SHA224, true
	case "1.2.840.10045.4.3.2":
		return crypto.SHA256, true
	case "1.2.840.10045.4.3.3":
		return crypto.SHA384, true
	case "1.2.840.10045.4.3.4":
		return crypto.SHA512, true
	default:
		return 0, false
	}
}

// certificateSignatureAlgorithm returns the signature algorithm identifier of the encoded certificate.
func certificateSignatureAlgorithm(raw []byte) (asn1.ObjectIdentifier, bool) {
	input := cryptobyte.String(raw)
	var cert, algorithm cryptobyte.String
	var oid asn1.ObjectIdentifier
	if !input.ReadASN1(&cert, cryptobyteasn1.SEQUENCE) ||
		!cert.SkipASN1(cryptobyteasn1.SEQUENCE) ||
		!cert.ReadASN1(&algorithm, cryptobyteasn1.SEQUENCE) ||
		!algorithm.ReadASN1ObjectIdentifier(&oid) {
		return nil, false
	}
	return oid, true
}

// verifyJavaCertificateSignature verifies the certificate's signature with the issuer's key. Unlike Go's
// CheckSignatureFrom, it accepts ECDSA with SHA-1 and SHA-224, as Java does for a chain outside the JDK's
// own trust store. Signature parameters are ignored as Java ignores them for ECDSA.
func verifyJavaCertificateSignature(cert *x509.Certificate, issuerKey any) error {
	key, ok := issuerKey.(*ecdsa.PublicKey)
	if !ok {
		return errors.New("signature check failed: unsupported issuer key")
	}
	oid, ok := certificateSignatureAlgorithm(cert.Raw)
	if !ok {
		return errors.New("signature check failed: malformed certificate")
	}
	hash, ok := javaSignatureHash(oid)
	if !ok {
		return fmt.Errorf("signature check failed: unsupported algorithm %s", oid)
	}
	h := hash.New()
	h.Write(cert.RawTBSCertificate)
	if !ecdsa.VerifyASN1(key, h.Sum(nil), cert.Signature) {
		return errors.New("signature check failed")
	}
	return nil
}

// javaPathExtensions holds the extensions that the PKIX checkers read, as Java parses them. Java ignores a
// non-critical extension it cannot parse, so such an extension is recorded as absent.
type javaPathExtensions struct {
	basicConstraints int // X509Certificate.getBasicConstraints: -1 if not a CA, else the path length.
	policies         *javaCertificatePolicies
	mappings         []javaPolicyMapping
	requireExplicit  int // -1 if absent.
	inhibitMapping   int // -1 if absent.
	skipCerts        int // -1 if absent, math.MaxInt32 for no limit.
}

type javaCertificatePolicies struct {
	critical bool
	policies []javaPolicyInformation
}

type javaPolicyInformation struct {
	oid           string
	hasQualifiers bool
}

type javaPolicyMapping struct {
	issuerDomain, subjectDomain string
}

// parseJavaPathExtensions parses the extensions used by the PKIX checkers with the rules of Java's extension
// classes. It fails if a critical one of them does not parse, as Java then rejects the certificate.
func parseJavaPathExtensions(cert *x509.Certificate) (javaPathExtensions, error) {
	r := javaPathExtensions{basicConstraints: -1, requireExplicit: -1, inhibitMapping: -1, skipCerts: -1}
	for _, e := range cert.Extensions {
		if !r.parse(e) && e.Critical {
			return javaPathExtensions{}, fmt.Errorf("invalid critical extension %s", e.Id)
		}
	}
	return r, nil
}

// parse records the extension if the PKIX checkers use it and Java can parse it. It reports false only for an
// extension of such a type that Java cannot parse.
func (r *javaPathExtensions) parse(e pkix.Extension) bool {
	var ok bool
	switch {
	case e.Id.Equal(oidExtensionBasicConstraintsID()):
		var bc int
		if bc, ok = parseJavaBasicConstraints(e.Value); ok {
			r.basicConstraints = bc
		}
	case e.Id.Equal(oidExtensionCertificatePolicies()):
		var p []javaPolicyInformation
		if p, ok = parseJavaCertificatePolicies(e.Value); ok {
			r.policies = &javaCertificatePolicies{critical: e.Critical, policies: p}
		}
	case e.Id.Equal(oidExtensionPolicyMappings()):
		r.mappings, ok = parseJavaPolicyMappings(e.Value)
	case e.Id.Equal(oidExtensionPolicyConstraints()):
		var require, inhibit int
		if require, inhibit, ok = parseJavaPolicyConstraints(e.Value); ok {
			r.requireExplicit, r.inhibitMapping = require, inhibit
		}
	case e.Id.Equal(oidExtensionInhibitAnyPolicy()) && e.Critical:
		// Java's InhibitAnyPolicyExtension refuses a non-critical extension, so such an extension is never present.
		var skip int
		if skip, ok = parseJavaInhibitAnyPolicy(e.Value); ok {
			r.skipCerts = skip
		}
	default:
		return true
	}
	return ok
}

// parseJavaBasicConstraints returns the value of getBasicConstraints for a basic constraints extension, read as
// Java's BasicConstraintsExtension does with BER allowed: Go's x509 parser checks the extension only in a
// certificate, so BER encodings reach this function from a CRL. A BOOLEAN of one byte is true if that byte is not
// zero, and the path length follows Java's integer rules (see javaBERInt32).
func parseJavaBasicConstraints(value []byte) (int, bool) {
	input := cryptobyte.String(value)
	tag, seq, ok := readJavaBERElement(&input)
	if !ok || tag != javaTagSequence || !input.Empty() {
		return 0, false
	}
	if seq.Empty() {
		return -1, true
	}
	tag, content, ok := readJavaBERElement(&seq)
	if !ok {
		return 0, false
	}
	if tag != javaTagBoolean {
		return -1, true // No cA field: not a CA, whatever follows.
	}
	if len(content) != 1 {
		return 0, false
	}
	ca := content[0] != 0
	pathLen := math.MaxInt32
	if !seq.Empty() {
		var lenTag byte
		if lenTag, content, ok = readJavaBERElement(&seq); !ok || lenTag != javaTagInteger {
			return 0, false
		}
		if pathLen, ok = javaBERInt32(content); !ok {
			return 0, false
		}
	}
	if !ca {
		return -1, true
	}
	return pathLen, true
}

const (
	javaHighTagNumber    = 0x1f
	javaConstructed      = 0x20
	javaIndefiniteLength = 0x80
	javaTagSequence      = 0x30
	javaTagOID           = 0x06
	javaTagBoolean       = 0x01
	javaTagInteger       = 0x02
)

// readJavaBERElement reads an element the way Java's DerInputStream.getDerValue reads it from an extension
// value, where BER is allowed: a one-byte tag with a tag number below 31, then a definite length in at most four
// bytes, minimal or not, that fits into a Java int, or an indefinite length for a constructed element. An
// indefinite-length element is first rewritten by javaConvertIndefinite, and its content is taken from the
// rewritten bytes; the input continues after the original element.
func readJavaBERElement(s *cryptobyte.String) (byte, cryptobyte.String, bool) {
	const headerSize = 2
	data := *s
	if len(data) < headerSize || data[0]&javaHighTagNumber == javaHighTagNumber {
		return 0, nil, false
	}
	tag := data[0]
	if data[1] != javaIndefiniteLength {
		length, n, ok := javaDefiniteLength(data[1:])
		if !ok || len(data)-1-n < length {
			return 0, nil, false
		}
		*s = data[1+n+length:]
		return tag, data[1+n : 1+n+length], true
	}
	if tag&javaConstructed == 0 {
		return 0, nil, false
	}
	converted, size, ok := javaConvertIndefinite(data)
	if !ok || len(converted) < headerSize {
		return 0, nil, false
	}
	length, n, ok := javaDefiniteLength(converted[1:])
	if !ok || len(converted)-1-n != length { // The converted element has exactly this length.
		return 0, nil, false
	}
	*s = data[size:]
	return tag, converted[1+n : 1+n+length], true
}

// javaDefiniteLength reads definite length octets as Java does with BER allowed and returns the length and the
// number of length octets: at most four octets after the first one, with a value that fits into a Java int.
func javaDefiniteLength(data []byte) (int, int, bool) {
	if len(data) == 0 || data[0] == javaIndefiniteLength {
		return 0, 0, false
	}
	if data[0]&javaIndefiniteLength == 0 {
		return int(data[0]), 1, true
	}
	n := int(data[0] &^ javaIndefiniteLength)
	length, ok := javaLongLength(data[1:], n)
	return length, 1 + n, ok
}

// javaLongLength reads the n octets of a long form length: at most four, with a value that fits into a Java int.
func javaLongLength(data []byte, n int) (int, bool) {
	const (
		maxLengthBytes = 4
		bitsPerByte    = 8
	)
	if n > maxLengthBytes || len(data) < n {
		return 0, false
	}
	length := 0 // At most four bytes, so it fits.
	for _, b := range data[:n] {
		length = length<<bitsPerByte | int(b)
	}
	return length, length <= math.MaxInt32
}

// javaIndefiniteSection is an indefinite length met by javaConvertIndefinite: the position after its 0x80 byte
// until its end-of-contents octets are found, then its definite length octets.
type javaIndefiniteSection struct {
	start    int
	change   int // The change of the size by the sections closed before this one was opened.
	lenBytes []byte
}

// javaEOCSize is the number of bytes that converting an indefinite length removes: the 0x80 byte and the two
// end-of-contents octets.
const javaEOCSize = 3

// javaConvertIndefinite is a port of DerIndefLenConverter.convertBytes as DerValue calls it for an element with
// an indefinite length at the start of data. The first pass finds the definite lengths, the second one writes the
// element with them. It returns the converted element and the size of the original one. Java also copies the bytes
// after the element, which takes quadratic time for a sequence of such elements, so they are left to the caller.
func javaConvertIndefinite(data []byte) ([]byte, int, bool) {
	sections, size, totalLenBytes, ok := javaIndefiniteSections(data)
	if !ok {
		return nil, 0, false
	}
	convertedSize := size + totalLenBytes
	if convertedSize < 0 {
		return nil, 0, false
	}
	out, ok := writeJavaDefinite(data[:size], sections, convertedSize)
	if !ok {
		return nil, 0, false
	}
	// The new lengths count the original bytes, so a non-minimal definite length inside leaves zero bytes at the
	// end of the converted element, as in Java.
	gap := convertedSize - len(out)
	if gap < 0 {
		return nil, 0, false
	}
	return append(out, make([]byte, gap)...), size, true
}

// javaIndefiniteSections is the first pass of DerIndefLenConverter.convertBytes. It walks the elements from the
// tag of the first one on, skipping the content of every definite-length element, and gives each indefinite
// length its definite length octets when its end-of-contents octets (00 00 at the place of a tag) are found,
// until the first one is closed. It returns the sections, the size of the element and the change of its size.
func javaIndefiniteSections(data []byte) ([]javaIndefiniteSection, int, int, bool) {
	const headerSize = 2
	var sections []javaIndefiniteSection
	var open []int // Indexes of the sections that are not closed yet, the innermost one is the last.
	totalLenBytes, pos := 0, 0
	for pos < len(data) {
		if pos+headerSize > len(data) {
			return nil, 0, 0, false
		}
		if data[pos] == 0 && data[pos+1] == 0 { // End-of-contents octets: close the innermost open section.
			if len(open) == 0 {
				return nil, 0, 0, false
			}
			innermost := &sections[open[len(open)-1]]
			open = open[:len(open)-1]
			if !innermost.close(pos, totalLenBytes) {
				return nil, 0, 0, false
			}
			totalLenBytes += len(innermost.lenBytes) - javaEOCSize
		}
		lenByte := data[pos+1]
		pos += headerSize
		if lenByte == javaIndefiniteLength {
			open = append(open, len(sections))
			sections = append(sections, javaIndefiniteSection{start: pos, change: totalLenBytes})
			continue
		}
		length, n, ok := javaInnerLength(data[pos-1:])
		if !ok {
			return nil, 0, 0, false
		}
		pos += n - 1 + length
		if len(open) == 0 {
			break
		}
	}
	if len(open) != 0 {
		return nil, 0, 0, false
	}
	return sections, pos, totalLenBytes, true
}

// javaInnerLength reads the definite length octets of an element inside an indefinite-length one, as
// javaDefiniteLength does. DerIndefLenConverter also wants at least one byte after a long form length.
func javaInnerLength(data []byte) (int, int, bool) {
	if data[0]&javaIndefiniteLength != 0 && len(data)-1 <= int(data[0]&^javaIndefiniteLength) {
		return 0, 0, false
	}
	return javaDefiniteLength(data)
}

// close sets the length octets of the section, whose end-of-contents octets are at pos. The length counts the
// original bytes, corrected by the sections closed inside this one: these are all the sections closed since it was
// opened, so their correction is the difference of the total changes. Java adds them up again for every section,
// which takes quadratic time for nested sections.
func (s *javaIndefiniteSection) close(pos, totalLenBytes int) bool {
	length := pos - s.start + totalLenBytes - s.change
	if length < 0 || length > math.MaxInt32 {
		return false
	}
	s.lenBytes = appendJavaLength(nil, uint32(length))
	return true
}

// writeJavaDefinite is the second pass of DerIndefLenConverter.convertBytes: it copies the elements without the
// end-of-contents octets, with the lengths of the sections for the indefinite ones and every definite length in
// the minimal form.
func writeJavaDefinite(data []byte, sections []javaIndefiniteSection, capacity int) ([]byte, bool) {
	const headerSize = 2
	out := make([]byte, 0, capacity)
	section := 0
	for pos := 0; pos < len(data); {
		for pos+1 < len(data) && data[pos] == 0 && data[pos+1] == 0 {
			pos += headerSize
		}
		if pos+1 >= len(data) {
			return out, pos == len(data) // A lone tag byte is not reached: the first pass walked the same elements.
		}
		out = append(out, data[pos])
		lenByte := data[pos+1]
		pos += headerSize
		if lenByte == javaIndefiniteLength {
			if section >= len(sections) {
				return nil, false
			}
			out = append(out, sections[section].lenBytes...)
			section++
			continue
		}
		length := int(lenByte)
		if lenByte&javaIndefiniteLength != 0 {
			n := int(lenByte &^ javaIndefiniteLength)
			length, _ = javaLongLength(data[pos:], n) // Checked by the first pass.
			pos += n
		}
		if length < 0 || length > math.MaxInt32 || length > len(data)-pos { // Not reached: see the first pass.
			return nil, false
		}
		out = appendJavaLength(out, uint32(length))
		out = append(out, data[pos:pos+length]...)
		pos += length
	}
	return out, true
}

// appendJavaLength appends the minimal definite length octets of the length, as DerIndefLenConverter writes them.
func appendJavaLength(b []byte, length uint32) []byte {
	const maxShortLength = 0x7f
	if length <= maxShortLength {
		return append(b, byte(length))
	}
	var octets [4]byte
	binary.BigEndian.PutUint32(octets[:], length)
	i := 0
	for octets[i] == 0 {
		i++
	}
	longForm := [...]byte{0x84, 0x83, 0x82, 0x81}
	return append(append(b, longForm[i]), octets[i:]...)
}

// readJavaBERInteger parses the content of an INTEGER as Java's DerValue.getBigInteger does with BER allowed:
// two's complement, not empty, redundant leading bytes allowed.
func readJavaBERInteger(content []byte) (*big.Int, bool) {
	if len(content) == 0 {
		return nil, false
	}
	v := new(big.Int).SetBytes(content)
	if content[0]&0x80 != 0 {
		const bitsPerByte = 8
		v.Sub(v, new(big.Int).Lsh(big.NewInt(1), uint(len(content))*bitsPerByte))
	}
	return v, true
}

// readJavaOID reads an OBJECT IDENTIFIER and returns it in the dotted form of Java's ObjectIdentifier.toString.
// It accepts what Java's ObjectIdentifier accepts: arcs of any size, which cryptobyte's ReadASN1ObjectIdentifier
// refuses from 2^31 on, in a non-empty encoding of at most 4096 bytes whose last byte ends an arc and where no
// arc starts with a 0x80 byte.
func readJavaOID(s *cryptobyte.String) (string, bool) {
	var enc cryptobyte.String
	if !s.ReadASN1(&enc, cryptobyteasn1.OBJECT_IDENTIFIER) {
		return "", false
	}
	return javaOIDString(enc)
}

// readJavaBEROID reads an OBJECT IDENTIFIER as readJavaOID does, with the BER lengths of readJavaBERElement.
func readJavaBEROID(s *cryptobyte.String) (string, bool) {
	tag, enc, ok := readJavaBERElement(s)
	if !ok || tag != javaTagOID {
		return "", false
	}
	return javaOIDString(enc)
}

// javaOIDString returns the dotted form of the content of an OBJECT IDENTIFIER; see readJavaOID.
func javaOIDString(enc []byte) (string, bool) {
	const (
		maxJavaOIDSize = 4096
		continuation   = 0x80
		arcsPerFirst   = 40
		maxFirstArc    = 2
	)
	if len(enc) == 0 || len(enc) > maxJavaOIDSize || enc[len(enc)-1]&continuation != 0 {
		return "", false
	}
	var sb strings.Builder
	start := 0 // The first byte of the current arc.
	for i, b := range enc {
		if i == start && b == continuation {
			return "", false
		}
		if b&continuation != 0 {
			continue
		}
		arc := oidArc(enc[start : i+1])
		start = i + 1
		if sb.Len() == 0 { // The first subidentifier holds the first two arcs.
			first := int64(maxFirstArc)
			if arc.IsInt64() && arc.Int64() < maxFirstArc*arcsPerFirst {
				first = arc.Int64() / arcsPerFirst
			}
			fmt.Fprintf(&sb, "%d.", first)
			arc.Sub(arc, big.NewInt(first*arcsPerFirst))
		} else {
			sb.WriteByte('.')
		}
		sb.WriteString(arc.String())
	}
	return sb.String(), true
}

// oidArc returns the number encoded in base 128, the highest bit of each byte is ignored. The bits are packed into
// bytes first: shifting a number for every byte takes quadratic time, and an arc can have 4096 bytes.
func oidArc(enc []byte) *big.Int {
	const (
		payloadMask = 0x7f
		payloadBits = 7
		byteBits    = 8
	)
	packed := make([]byte, (len(enc)*payloadBits+byteBits-1)/byteBits)
	var acc, bits uint
	pos := len(packed)
	for _, b := range slices.Backward(enc) {
		acc |= uint(b&payloadMask) << bits
		bits += payloadBits
		if bits >= byteBits {
			pos--
			packed[pos] = byte(acc) // #nosec G115: the higher bits are kept in acc.
			acc >>= byteBits
			bits -= byteBits
		}
	}
	if bits > 0 {
		packed[0] = byte(acc) // #nosec G115: less than 8 bits are left.
	}
	return new(big.Int).SetBytes(packed)
}

// parseJavaCertificatePolicies parses a certificate policies extension as Java's CertificatePoliciesExtension
// and PolicyInformation do, with BER allowed. Policy qualifiers, if present, are a non-empty sequence of
// sequences that start with an object identifier; anything after the qualifiers is ignored.
func parseJavaCertificatePolicies(value []byte) ([]javaPolicyInformation, bool) {
	input := cryptobyte.String(value)
	tag, seq, ok := readJavaBERElement(&input)
	if !ok || tag != javaTagSequence || !input.Empty() {
		return nil, false
	}
	var r []javaPolicyInformation
	for !seq.Empty() {
		infoTag, info, infoOK := readJavaBERElement(&seq)
		if !infoOK || infoTag != javaTagSequence {
			return nil, false
		}
		oid, oidOK := readJavaBEROID(&info)
		if !oidOK {
			return nil, false
		}
		p := javaPolicyInformation{oid: oid}
		if !info.Empty() {
			if !readJavaPolicyQualifiers(&info) {
				return nil, false
			}
			p.hasQualifiers = true
		}
		r = append(r, p)
	}
	return r, true
}

// readJavaPolicyQualifiers reads the policy qualifiers of a policy information as Java's PolicyInformation and
// PolicyQualifierInfo do: a non-empty sequence of sequences that start with an object identifier.
func readJavaPolicyQualifiers(info *cryptobyte.String) bool {
	tag, qualifiers, ok := readJavaBERElement(info)
	if !ok || tag != javaTagSequence || qualifiers.Empty() {
		return false
	}
	for !qualifiers.Empty() {
		qTag, q, qOK := readJavaBERElement(&qualifiers)
		if !qOK || qTag != javaTagSequence {
			return false
		}
		if _, oidOK := readJavaBEROID(&q); !oidOK {
			return false
		}
	}
	return true
}

// parseJavaPolicyMappings parses a policy mappings extension as Java's PolicyMappingsExtension does, with BER
// allowed (Go's x509 parser checks the extension only in a certificate): a sequence of sequences that start with
// two object identifiers; anything after them in a mapping is ignored.
func parseJavaPolicyMappings(value []byte) ([]javaPolicyMapping, bool) {
	input := cryptobyte.String(value)
	tag, seq, ok := readJavaBERElement(&input)
	if !ok || tag != javaTagSequence || !input.Empty() {
		return nil, false
	}
	var r []javaPolicyMapping
	for !seq.Empty() {
		mTag, m, mOK := readJavaBERElement(&seq)
		if !mOK || mTag != javaTagSequence {
			return nil, false
		}
		issuer, issuerOK := readJavaBEROID(&m)
		if !issuerOK {
			return nil, false
		}
		subject, subjectOK := readJavaBEROID(&m)
		if !subjectOK {
			return nil, false
		}
		r = append(r, javaPolicyMapping{issuerDomain: issuer, subjectDomain: subject})
	}
	return r, true
}

// parseJavaPolicyConstraints parses a policy constraints extension as Java's PolicyConstraintsExtension does,
// with BER allowed: the two primitive fields in any order, each at most once unless the previous value was -1.
// An absent field is -1. Go's x509 parser reads only a leading [0] and then a [1], so BER encodings of the fields
// after them reach this function.
func parseJavaPolicyConstraints(value []byte) (int, int, bool) {
	const (
		javaTagRequire = 0x80
		javaTagInhibit = 0x81
	)
	input := cryptobyte.String(value)
	tag, seq, ok := readJavaBERElement(&input)
	if !ok || tag != javaTagSequence || !input.Empty() {
		return 0, 0, false
	}
	require, inhibit := -1, -1
	for !seq.Empty() {
		fieldTag, content, fieldOK := readJavaBERElement(&seq)
		if !fieldOK {
			return 0, 0, false
		}
		v, intOK := javaBERInt32(content)
		switch {
		case fieldTag == javaTagRequire && require == -1 && intOK:
			require = v
		case fieldTag == javaTagInhibit && inhibit == -1 && intOK:
			inhibit = v
		default:
			return 0, 0, false
		}
	}
	return require, inhibit, true
}

// javaBERInt32 parses the content of an INTEGER as readJavaBERInteger does and requires it to fit into a Java
// int, as DerValue.getInteger does.
func javaBERInt32(content []byte) (int, bool) {
	v, ok := readJavaBERInteger(content)
	if !ok || !v.IsInt64() || v.Int64() < math.MinInt32 || v.Int64() > math.MaxInt32 {
		return 0, false
	}
	return int(v.Int64()), true
}

// parseJavaInhibitAnyPolicy parses an inhibit anyPolicy extension as Java's InhibitAnyPolicyExtension does, with
// BER allowed (Go's x509 parser checks the extension only in a certificate) and Java's integer rules: -1 means no
// limit, smaller values are invalid.
func parseJavaInhibitAnyPolicy(value []byte) (int, bool) {
	input := cryptobyte.String(value)
	tag, content, ok := readJavaBERElement(&input)
	if !ok || tag != javaTagInteger || !input.Empty() {
		return 0, false
	}
	skip, ok := javaBERInt32(content)
	if !ok || skip < -1 {
		return 0, false
	}
	if skip == -1 {
		return math.MaxInt32, true
	}
	return skip, true
}
