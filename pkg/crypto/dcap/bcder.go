package dcap

import (
	"bytes"
	"errors"
	"slices"
)

// errNotCanonicalDER means that BouncyCastle either rejects a certificate or encodes it again differently.
var errNotCanonicalDER = errors.New("certificate is not in canonical DER")

// checkCanonicalCertificate implements isCanonicalDer of Scala's PckCertificateChain: BouncyCastle 1.87 parses
// the certificate with Certificate.getInstance, a new TBSCertificate is built from its ten fields and a new
// Certificate from that, and the DER encoding of the result must equal the input.
//
// The new TBSCertificate leaves out a version field of value 0 and a critical flag that is false, and encodes its
// fields in their fixed order. Every element is then encoded as BouncyCastle's toDERObject does: definite lengths
// in the shortest form, primitive strings, a BOOLEAN as 0x00 or 0xff, a BIT STRING with its unused bits cleared,
// a GeneralizedTime in UTC in its DER form and the elements of a SET in order. The values of OCTET STRINGs and
// BIT STRINGs, such as extension values, are kept as they are.
//
// Instead of building the new encoding with every change, the function rejects each element that the encoding
// would change and then compares the encoding of the rest, which differs from the input only in lengths and in
// the forms of the tags.
func checkCanonicalCertificate(der []byte) error {
	root, err := parseBCElement(der)
	if err != nil {
		return err
	}
	const certificateFields = 3 // TBSCertificate, signatureAlgorithm and signatureValue.
	if !root.isSequence() || len(root.children) != certificateFields {
		return errNotCanonicalDER
	}
	if tErr := checkBCTBSCertificate(root.children[0]); tErr != nil {
		return tErr
	}
	if !isBCAlgorithmIdentifier(root.children[1]) || !root.children[2].isUniversalPrimitive(bcTagBitString) {
		return errNotCanonicalDER
	}
	encoded, err := root.der()
	if err != nil {
		return err
	}
	if !bytes.Equal(encoded, der) {
		return errNotCanonicalDER
	}
	return nil
}

func (e *bcElement) isSequence() bool { return e.isUniversal(bcTagSequence) && e.constructed }

func (e *bcElement) isUniversalPrimitive(tagNo int) bool {
	return e.isUniversal(tagNo) && !e.constructed
}

func (e *bcElement) isContextSpecific(tagNo int) bool {
	return e.class == berContextSpecific && e.tagNo == tagNo
}

// TBSCertificate field positions after the optional version.
const (
	tbsSerialNumber = iota
	tbsSignature
	tbsIssuer
	tbsValidity
	tbsSubject
	tbsSubjectPublicKeyInfo
	tbsRequiredFields
)

// Tag numbers of the optional fields of TBSCertificate.
const (
	tbsVersionTag         = 0
	tbsIssuerUniqueIDTag  = 1
	tbsSubjectUniqueIDTag = 2
	tbsExtensionsTag      = 3
)

// checkBCTBSCertificate applies the rules of BouncyCastle's TBSCertificate parser and of its constructor, and
// rejects the fields that the new TBSCertificate encodes differently from the input in their content.
func checkBCTBSCertificate(tbs *bcElement) error {
	if !tbs.isSequence() || len(tbs.children) == 0 {
		return errNotCanonicalDER
	}
	fields := tbs.children
	version := byte(0)
	if fields[0].isTagged() {
		v, ok := bcVersion(fields[0])
		if !ok {
			return errNotCanonicalDER
		}
		version, fields = v, fields[1:]
	}
	if len(fields) < tbsRequiredFields {
		return errNotCanonicalDER
	}
	if !fields[tbsSerialNumber].isUniversalPrimitive(bcTagInteger) ||
		!isBCAlgorithmIdentifier(fields[tbsSignature]) ||
		!isBCName(fields[tbsIssuer]) || len(fields[tbsIssuer].children) == 0 ||
		!isBCValidity(fields[tbsValidity]) ||
		!isBCName(fields[tbsSubject]) ||
		!isBCSubjectPublicKeyInfo(fields[tbsSubjectPublicKeyInfo]) {
		return errNotCanonicalDER
	}
	return checkBCTBSExtras(fields[tbsRequiredFields:], version)
}

// bcVersion reads the version field: [0] EXPLICIT INTEGER of the value 1 (version 2) or 2 (version 3). The value
// 0 is the default, which the new TBSCertificate leaves out; other values are rejected by BouncyCastle.
func bcVersion(field *bcElement) (byte, bool) {
	const v2, v3 = 1, 2
	if !field.isContextSpecific(tbsVersionTag) || !field.constructed || len(field.children) != 1 {
		return 0, false
	}
	value := field.children[0]
	if !value.isUniversalPrimitive(bcTagInteger) || len(value.content) != 1 {
		return 0, false
	}
	if v := value.content[0]; v == v2 || v == v3 {
		return v, true
	}
	return 0, false
}

// checkBCTBSExtras checks the fields after the subject public key: the unique identifiers [1] and [2] and the
// extensions [3], each at most once and in this order, none in version 1 and no extensions in version 2.
func checkBCTBSExtras(extras []*bcElement, version byte) error {
	const v1, v2 = 0, 1
	if len(extras) != 0 && version == v1 {
		return errNotCanonicalDER
	}
	lastTag := 0
	for _, e := range extras {
		if e.class != berContextSpecific || e.tagNo <= lastTag {
			return errNotCanonicalDER
		}
		lastTag = e.tagNo
		switch e.tagNo {
		case tbsIssuerUniqueIDTag, tbsSubjectUniqueIDTag:
			// [1] IMPLICIT BIT STRING; the constructed form is encoded again as a primitive one.
			if e.constructed || checkBCBitStringContents(e.content) != nil || !hasClearUnusedBits(e.content) {
				return errNotCanonicalDER
			}
		case tbsExtensionsTag:
			if version == v2 || !e.constructed || len(e.children) != 1 || !isBCExtensions(e.children[0]) {
				return errNotCanonicalDER
			}
		default:
			return errNotCanonicalDER
		}
	}
	return nil
}

// isBCAlgorithmIdentifier reports whether the element is an AlgorithmIdentifier: an OID and optional parameters.
func isBCAlgorithmIdentifier(e *bcElement) bool {
	return e.isSequence() && len(e.children) >= 1 && len(e.children) <= 2 &&
		e.children[0].isUniversalPrimitive(bcTagOID)
}

// isBCName reports whether the element is an X500Name: a SEQUENCE of SETs. The attributes are not parsed.
func isBCName(e *bcElement) bool {
	if !e.isSequence() {
		return false
	}
	for _, rdn := range e.children {
		if !rdn.isUniversal(bcTagSet) || !rdn.constructed {
			return false
		}
	}
	return true
}

// isBCValidity reports whether the element is a Validity: two times, each a UTCTime or a GeneralizedTime.
func isBCValidity(e *bcElement) bool {
	const validityFields = 2
	if !e.isSequence() || len(e.children) != validityFields {
		return false
	}
	for _, t := range e.children {
		if !t.isUniversalPrimitive(bcTagUTCTime) && !t.isUniversalPrimitive(bcTagGeneralizedTime) {
			return false
		}
	}
	return true
}

// isBCSubjectPublicKeyInfo reports whether the element is an AlgorithmIdentifier and a BIT STRING.
func isBCSubjectPublicKeyInfo(e *bcElement) bool {
	const spkiFields = 2
	return e.isSequence() && len(e.children) == spkiFields && isBCAlgorithmIdentifier(e.children[0]) &&
		e.children[1].isUniversalPrimitive(bcTagBitString)
}

// isBCExtensions reports whether the element is a SEQUENCE of extensions, possibly empty, with distinct OIDs,
// each encoded as the new Extension encodes it: the critical flag is present only if true, as 0xff.
func isBCExtensions(e *bcElement) bool {
	const withoutCritical, withCritical = 2, 3
	if !e.isSequence() {
		return false
	}
	ids := make([][]byte, 0, len(e.children))
	for _, ext := range e.children {
		if !ext.isSequence() || (len(ext.children) != withoutCritical && len(ext.children) != withCritical) {
			return false
		}
		id, value := ext.children[0], ext.children[len(ext.children)-1]
		if !id.isUniversalPrimitive(bcTagOID) || !value.isUniversalPrimitive(bcTagOctetString) {
			return false
		}
		if len(ext.children) == withCritical {
			const bcTrue = 0xff
			critical := ext.children[1]
			if !critical.isUniversalPrimitive(bcTagBoolean) || critical.content[0] != bcTrue {
				return false
			}
		}
		if slices.ContainsFunc(ids, func(b []byte) bool { return bytes.Equal(b, id.content) }) {
			return false // Repeated extension.
		}
		ids = append(ids, id.content)
	}
	return true
}

// der returns the encoding of the element as BouncyCastle's DER encoding of its toDERObject, or
// errNotCanonicalDER if that encoding would change the content of a primitive element, the form of a string or
// the order of the elements of a SET.
func (e *bcElement) der() ([]byte, error) {
	content, err := e.derContent()
	if err != nil {
		return nil, err
	}
	out := appendDERLength(bcIdentifier(e.class, e.constructed, e.tagNo), len(content))
	return append(out, content...), nil
}

func (e *bcElement) derContent() ([]byte, error) {
	if !e.constructed {
		if !e.isTagged() && !isDERPrimitiveContent(e.tagNo, e.content) {
			return nil, errNotCanonicalDER
		}
		return e.content, nil
	}
	if !e.isTagged() {
		switch e.tagNo {
		case bcTagSequence, bcTagSet:
		case bcTagExternal:
			if !isDERExternalContent(e.children[len(e.children)-1]) {
				return nil, errNotCanonicalDER
			}
		default: // Constructed BIT STRING and OCTET STRING, encoded again as primitive ones.
			return nil, errNotCanonicalDER
		}
	}
	var content []byte
	var previous []byte
	for _, c := range e.children {
		encoded, err := c.der()
		if err != nil {
			return nil, err
		}
		if e.isUniversal(bcTagSet) && previous != nil && compareBCSetEncodings(previous, encoded) > 0 {
			return nil, errNotCanonicalDER
		}
		previous = encoded
		content = append(content, encoded...)
	}
	return content, nil
}

// isDERPrimitiveContent reports whether DER encoding keeps the content of a universal primitive element.
func isDERPrimitiveContent(tagNo int, c []byte) bool {
	switch tagNo {
	case bcTagBoolean:
		const bcFalse, bcTrue = 0x00, 0xff
		return c[0] == bcFalse || c[0] == bcTrue
	case bcTagBitString:
		return hasClearUnusedBits(c)
	case bcTagGeneralizedTime:
		return isDERGeneralizedTime(c)
	default:
		return true
	}
}

// isDERExternalContent checks the encoding of an EXTERNAL, the last element of its sequence, which DERExternal
// encodes again as [0] EXPLICIT, [1] IMPLICIT OCTET STRING or [2] IMPLICIT BIT STRING. The element has passed
// checkBCExternal.
func isDERExternalContent(e *bcElement) bool {
	const octetString, bitString = 1, 2
	switch e.tagNo {
	case octetString:
		return !e.constructed
	case bitString:
		return !e.constructed && hasClearUnusedBits(e.content)
	default:
		return true
	}
}

// hasClearUnusedBits reports whether the unused bits of BIT STRING contents are zero, as DERBitString encodes them.
func hasClearUnusedBits(c []byte) bool {
	const allBits = 0xff
	padBits := c[0]
	return padBits == 0 || c[len(c)-1]&^(allBits<<padBits) == 0
}

// isDERGeneralizedTime reports whether DERGeneralizedTime keeps the content of a GeneralizedTime that passed
// isBCValidGeneralizedTime. A time with a zone offset or in local time is kept. A time in UTC is encoded with the
// minutes and seconds and with a fraction of a second after '.' without trailing zeros.
func isDERGeneralizedTime(c []byte) bool {
	const (
		secondsEnd     = 14 // YYYYMMDDHHMMSS.
		minutesOffset  = 10
		fractionOffset = secondsEnd + 1
	)
	n := len(c)
	if c[n-1] != 'Z' {
		return true
	}
	if n <= secondsEnd || !isTimeDigits(c, minutesOffset, secondsEnd-minutesOffset) {
		return false
	}
	if n == secondsEnd+1 {
		return true
	}
	return c[secondsEnd] == '.' && n > fractionOffset+1 && c[n-2] != '0'
}

// compareBCSetEncodings is ASN1Set.compareEncodings of BouncyCastle 1.87, the order of the DER encodings of the
// elements of a SET: the identifier octet without the constructed bit, then the octets up to the shorter length.
func compareBCSetEncodings(a, b []byte) int {
	a0, b0 := a[0]&^berConstructed, b[0]&^berConstructed
	if a0 != b0 {
		if a0 < b0 {
			return -1
		}
		return 1
	}
	last := min(len(a), len(b))
	return bytes.Compare(a[1:last], b[1:last])
}

// bcIdentifier returns the identifier octets of an element in the shortest form.
func bcIdentifier(class byte, constructed bool, tagNo int) []byte {
	const continuation, valueBits, bitsPerOctet = 0x80, 0x7f, 7
	first := class
	if constructed {
		first |= berConstructed
	}
	if tagNo < berHighTagNumber {
		return []byte{first | byte(tagNo)} //nolint:gosec // Below 31.
	}
	out := []byte{first | berHighTagNumber}
	var stack [5]byte
	i := len(stack) - 1
	stack[i] = byte(tagNo & valueBits)
	for tagNo >>= bitsPerOctet; tagNo > 0; tagNo >>= bitsPerOctet {
		i--
		stack[i] = byte(tagNo&valueBits) | continuation
	}
	return append(out, stack[i:]...)
}

// appendDERLength appends a definite length in the shortest form.
func appendDERLength(out []byte, n int) []byte {
	const longForm, maxShortForm, bitsPerOctet = 0x80, 0x7f, 8
	if n <= maxShortForm {
		return append(out, byte(n)) //nolint:gosec // At most 127.
	}
	var octets []byte
	for ; n > 0; n >>= bitsPerOctet {
		octets = append([]byte{byte(n)}, octets...)
	}
	out = append(out, longForm|byte(len(octets))) //nolint:gosec // At most 8 octets.
	return append(out, octets...)
}
