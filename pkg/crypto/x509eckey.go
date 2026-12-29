package crypto

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"fmt"
	"slices"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
)

const (
	uncompressedPointPrefix = 4
	compressedEvenPrefix    = 2
	compressedOddPrefix     = 3
)

// invalidP256Key is a P-256 key that Java reads from a certificate but that Scala cannot verify a signature
// with: an uncompressed point in an encoding other than the standard 65 bytes without unused bits, or a point
// that is not valid. Scala verifies with Conscrypt, which hands the key's encoding to BoringSSL, and BoringSSL
// rejects all of these. Go's signature checks do not know the type and fail as well.
type invalidP256Key struct {
	xy []byte // X || Y, 32 bytes each.
}

// p256AlgorithmIdentifier is the DER encoding of the algorithm identifier of a P-256 key:
// SEQUENCE { OID id-ecPublicKey, OID prime256v1 }.
func p256AlgorithmIdentifier() []byte {
	return []byte{
		0x30, 0x13,
		0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01,
		0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07,
	}
}

// certificateParts are the encodings of a DER certificate that a parse copy is built from.
type certificateParts struct {
	tbs, spki []byte // The signed part and the subject public key info.
	// The fields of the signed part before the issuer, the issuer, the validity and the subject.
	beforeIssuer, issuer, validity, subject []byte
	afterKey                                []byte // The fields of the signed part after the subject public key info.
	afterTBS                                []byte // The signature algorithm, the signature and anything after them.
}

// splitCertificate splits a certificate in DER into the parts that a parse copy is built from.
func splitCertificate(der []byte) (certificateParts, bool) {
	input := cryptobyte.String(der)
	var cert, tbsElement, tbs, issuer, validity, subject, spkiElement cryptobyte.String
	if !input.ReadASN1(&cert, cryptobyteasn1.SEQUENCE) ||
		!cert.ReadASN1Element(&tbsElement, cryptobyteasn1.SEQUENCE) {
		return certificateParts{}, false
	}
	tbs = tbsElement
	if !tbs.ReadASN1(&tbs, cryptobyteasn1.SEQUENCE) {
		return certificateParts{}, false
	}
	fields := tbs
	if !tbs.SkipOptionalASN1(cryptobyteasn1.Tag(0).Constructed().ContextSpecific()) ||
		!tbs.SkipASN1(cryptobyteasn1.INTEGER) || // Serial number.
		!tbs.SkipASN1(cryptobyteasn1.SEQUENCE) { // Signature algorithm.
		return certificateParts{}, false
	}
	beforeIssuer := fields[:len(fields)-len(tbs)]
	if !tbs.ReadASN1Element(&issuer, cryptobyteasn1.SEQUENCE) ||
		!tbs.ReadASN1Element(&validity, cryptobyteasn1.SEQUENCE) ||
		!tbs.ReadASN1Element(&subject, cryptobyteasn1.SEQUENCE) ||
		!tbs.ReadASN1Element(&spkiElement, cryptobyteasn1.SEQUENCE) {
		return certificateParts{}, false
	}
	return certificateParts{
		tbs:          tbsElement,
		spki:         spkiElement,
		beforeIssuer: beforeIssuer,
		issuer:       issuer,
		validity:     validity,
		subject:      subject,
		afterKey:     tbs,
		afterTBS:     cert,
	}, true
}

// readJavaP256Key finds a P-256 key that Java accepts and Go's parser does not read the same way. Java's
// X509Key reads the key BIT STRING with its unused bits cleared, and ECUtil.decodePoint takes any encoding that
// starts with 0x04 and whose length less one, halved and rounded down, is 32: X and Y are the next two 32-byte
// strings and a 66th byte is ignored. Java does not check that the point is on the curve, nor that the
// coordinates are below the field prime; that happens only when the key verifies a signature. When SunEC
// rejects a key, the JDK's KeyFactory falls back to Conscrypt, which Scala installs: BoringSSL reads a valid
// compressed point with no unused bits. Go's parser shifts the bytes right by the unused bits and rejects any
// other length, any point that is not on the curve and any compressed point. It returns false for a key that
// Go reads as Java does and for any key that is not a P-256 key in DER. The key is returned as Java reads it:
// an ecdsa.PublicKey for a valid compressed point, which Conscrypt verifies with, otherwise an invalidP256Key.
func readJavaP256Key(spkiElement []byte) (crypto.PublicKey, bool) {
	var spki, algorithm, bits cryptobyte.String
	input := cryptobyte.String(spkiElement)
	if !input.ReadASN1(&spki, cryptobyteasn1.SEQUENCE) ||
		!spki.ReadASN1Element(&algorithm, cryptobyteasn1.SEQUENCE) ||
		!bytes.Equal(algorithm, p256AlgorithmIdentifier()) ||
		!spki.ReadASN1(&bits, cryptobyteasn1.BIT_STRING) || !spki.Empty() {
		return nil, false
	}
	const maxUnusedBits = 7
	if len(bits) < 2 || bits[0] > maxUnusedBits {
		return nil, false
	}
	unused := bits[0]
	if unused == 0 && len(bits) == 2+p256CoordinateSize &&
		(bits[1] == compressedEvenPrefix || bits[1] == compressedOddPrefix) {
		x, y := elliptic.UnmarshalCompressed(elliptic.P256(), bits[1:])
		if x == nil {
			return nil, false // Neither SunEC nor BoringSSL reads it.
		}
		point := make([]byte, 1+2*p256CoordinateSize)
		point[0] = uncompressedPointPrefix
		x.FillBytes(point[1 : 1+p256CoordinateSize])
		y.FillBytes(point[1+p256CoordinateSize:])
		key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
		if err != nil {
			return nil, false // Not reached: the point was just decompressed.
		}
		return key, true
	}
	point := bytes.Clone(bits[1:])
	point[len(point)-1] &^= 1<<unused - 1 // Java clears the unused bits.
	if point[0] != uncompressedPointPrefix || (len(point)-1)/2 != p256CoordinateSize {
		return nil, false
	}
	if unused == 0 && len(point) == 1+2*p256CoordinateSize {
		if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point); err == nil {
			return nil, false // Go reads this key as Java does.
		}
	}
	return &invalidP256Key{xy: point[1 : 1+2*p256CoordinateSize]}, true
}

// validP256KeyInfo returns the subject public key info of a P-256 key at the generator, which Go's parser
// accepts: SEQUENCE { algorithm, BIT STRING { 0x04 || Gx || Gy } }.
func validP256KeyInfo() []byte {
	const spkiLength, bitStringLength = 0x59, 0x42
	generator := elliptic.P256().Params()
	return slices.Concat(
		[]byte{byte(cryptobyteasn1.SEQUENCE), spkiLength},
		p256AlgorithmIdentifier(),
		[]byte{byte(cryptobyteasn1.BIT_STRING), bitStringLength, 0, uncompressedPointPrefix},
		generator.Gx.FillBytes(make([]byte, p256CoordinateSize)),
		generator.Gy.FillBytes(make([]byte, p256CoordinateSize)),
	)
}

// buildParseCopy returns the certificate made of the given parts. The copy is only parsed; its signature does
// not cover it.
func buildParseCopy(parts certificateParts) ([]byte, error) {
	var b cryptobyte.Builder
	b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddBytes(parts.beforeIssuer)
			b.AddBytes(parts.issuer)
			b.AddBytes(parts.validity)
			b.AddBytes(parts.subject)
			b.AddBytes(parts.spki)
			b.AddBytes(parts.afterKey)
		})
		b.AddBytes(parts.afterTBS)
	})
	return b.Bytes()
}

// parseCertificateLikeJava parses a DER certificate with Go's parser where Go reads it as Java does, and
// otherwise from a copy that Go reads as Java reads the original:
//   - a P-256 key that Java reads differently from Go's parser (see readJavaP256Key) is replaced by a valid key,
//     and the result holds the key as Java reads it: an ecdsa.PublicKey for a valid compressed point, which
//     Conscrypt verifies with, otherwise an invalidP256Key, which fails every signature check, as such a key
//     does with Conscrypt (checked with Conscrypt 2.10.0 on Temurin 21.0.13);
//   - the unique identifiers are left out (see readJavaUniqueIDs), which Go's parser does not keep, but skips
//     only in the primitive form and in DER, so that it misses the extensions after a constructed one;
//   - a critical authority key identifier, subject key identifier or authority information access extension,
//     which Go's parser rejects and Java reads as a non-critical one, is copied without its critical flag (see
//     withoutGoRefusedCriticality); the result marks it critical again, so that a certificate in the path is
//     still rejected for it, as Java does;
//   - the validity dates are read as Java reads them (see parseJavaTime): a date that Java rejects fails the
//     parse, and a date that is not in the form of RFC 5280 is replaced by a placeholder in the copy, and the
//     result holds the date as Java reads it;
//   - an issuer or subject name with an attribute value that Go's parser rejects and Java accepts (see
//     goParsesName) is replaced by a placeholder name in the copy; the result holds the original encoding in
//     RawIssuer or RawSubject and an empty Issuer or Subject. Java's rules for names are applied to the
//     original encodings by checkJavaCertificateStructure.
//
// The result holds the original encodings.
func parseCertificateLikeJava(der []byte) (*x509.Certificate, error) {
	parts, ok := splitCertificate(der)
	if !ok {
		return parseOneCertificate(der)
	}
	validity, err := readJavaValidity(parts.validity)
	if err != nil {
		return nil, fmt.Errorf("failed to parse certificates: %w", err)
	}
	key, hasJavaKey := readJavaP256Key(parts.spki)
	afterKey := parts.afterKey
	if n, _, _, idsErr := readJavaUniqueIDs(afterKey); idsErr == nil && n > 0 {
		afterKey = afterKey[n:]
	}
	extensions, cleared := withoutGoRefusedCriticality(afterKey)
	issuerField, issuerReplaced := parseCopyName(parts.issuer)
	subjectField, subjectReplaced := parseCopyName(parts.subject)
	if !hasJavaKey && len(afterKey) == len(parts.afterKey) && len(cleared) == 0 && validity.canonical &&
		!issuerReplaced && !subjectReplaced {
		return parseOneCertificate(der)
	}
	copyParts := parts
	copyParts.issuer, copyParts.subject, copyParts.afterKey = issuerField, subjectField, extensions
	if !validity.canonical {
		copyParts.validity = placeholderValidity()
	}
	if hasJavaKey {
		copyParts.spki = validP256KeyInfo()
	}
	parseCopy, err := buildParseCopy(copyParts)
	if err != nil {
		return nil, fmt.Errorf("failed to parse certificates: %w", err)
	}
	cert, err := parseOneCertificate(parseCopy)
	if err != nil {
		return nil, err
	}
	cert.Raw = der
	cert.RawTBSCertificate = parts.tbs
	cert.RawIssuer, cert.RawSubject = parts.issuer, parts.subject
	if issuerReplaced {
		cert.Issuer = pkix.Name{}
	}
	if subjectReplaced {
		cert.Subject = pkix.Name{}
	}
	cert.NotBefore, cert.NotAfter = validity.notBefore, validity.notAfter
	for i := range cert.Extensions {
		if slices.ContainsFunc(cleared, cert.Extensions[i].Id.Equal) {
			cert.Extensions[i].Critical = true
		}
	}
	if hasJavaKey {
		cert.RawSubjectPublicKeyInfo = parts.spki
		cert.PublicKey = key
	}
	return cert, nil
}

// withoutGoRefusedCriticality returns the fields of the signed part of a certificate that follow the unique
// identifiers, with the critical flag removed from the extensions that Go's parser rejects as critical
// (authority key identifier, subject key identifier and authority information access), and the identifiers of
// those extensions. Java reads them whatever their criticality. Data after the extensions sequence inside the
// [3] element and after the [3] element itself, which both Java and Go's parser ignore, is kept as it is. The
// fields are returned unchanged if the extensions do not parse in DER, which Go's parser then rejects, or if no
// such extension is critical.
func withoutGoRefusedCriticality(field []byte) ([]byte, []asn1.ObjectIdentifier) {
	const extensionsTagNumber = 3 // [3] in TBSCertificate.
	extensionsTag := cryptobyteasn1.Tag(extensionsTagNumber).Constructed().ContextSpecific()
	input := cryptobyte.String(field)
	var outer, seq cryptobyte.String
	if !input.ReadASN1(&outer, extensionsTag) || !outer.ReadASN1(&seq, cryptobyteasn1.SEQUENCE) {
		return field, nil
	}
	// The data after the extensions sequence inside [3] and after [3], both ignored by Java and Go's parser.
	afterSequence, afterExtensions := []byte(outer), []byte(input)
	var cleared []asn1.ObjectIdentifier
	var elements [][]byte
	for !seq.Empty() {
		var element, ext cryptobyte.String
		var oid asn1.ObjectIdentifier
		var critical bool
		if !seq.ReadASN1Element(&element, cryptobyteasn1.SEQUENCE) {
			return field, nil
		}
		body := element
		if !body.ReadASN1(&ext, cryptobyteasn1.SEQUENCE) {
			return field, nil
		}
		oidElement := ext
		if !ext.ReadASN1ObjectIdentifier(&oid) {
			return field, nil
		}
		oidElement = oidElement[:len(oidElement)-len(ext)]
		if !ext.PeekASN1Tag(cryptobyteasn1.BOOLEAN) || !ext.ReadASN1Boolean(&critical) || !critical ||
			!isGoRefusedCriticalExtension(oid) {
			elements = append(elements, element)
			continue
		}
		var b cryptobyte.Builder
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddBytes(oidElement)
			b.AddBytes(ext) // The value after the flag.
		})
		copied, err := b.Bytes()
		if err != nil {
			return field, nil
		}
		elements = append(elements, copied)
		cleared = append(cleared, oid)
	}
	if len(cleared) == 0 {
		return field, nil
	}
	var b cryptobyte.Builder
	b.AddASN1(extensionsTag, func(b *cryptobyte.Builder) {
		b.AddASN1(cryptobyteasn1.SEQUENCE, func(b *cryptobyte.Builder) {
			for _, e := range elements {
				b.AddBytes(e)
			}
		})
		b.AddBytes(afterSequence)
	})
	b.AddBytes(afterExtensions)
	out, err := b.Bytes()
	if err != nil {
		return field, nil
	}
	return out, cleared
}

// isGoRefusedCriticalExtension reports whether Go's x509 parser rejects a certificate with a critical extension
// of this type ("incorrectly marked critical").
func isGoRefusedCriticalExtension(oid asn1.ObjectIdentifier) bool {
	return oid.Equal(oidExtensionAuthorityKeyID()) || oid.Equal(oidExtensionSubjectKeyID()) ||
		oid.Equal(oidExtensionAuthorityInfoAccess())
}

func parseOneCertificate(der []byte) (*x509.Certificate, error) {
	certs, err := ParseCertificates([][]byte{der})
	if err != nil {
		return nil, err
	}
	return certs[0], nil
}
