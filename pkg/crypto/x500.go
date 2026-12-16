package crypto

import (
	"encoding/asn1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/crypto/cryptobyte"
	cryptobyteasn1 "golang.org/x/crypto/cryptobyte/asn1"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/unicode/rangetable"
)

// x500AVA is an attribute type and value of a distinguished name. The value is kept as its DER element,
// with its tag and content, because Java compares values of different string types differently.
type x500AVA struct {
	oid     string // In the dotted form of Java's ObjectIdentifier.toString.
	tag     cryptobyteasn1.Tag
	element []byte // The whole DER element of the value.
	content []byte // The content of the value.
}

// x500Name is a distinguished name as a sequence of relative distinguished names in DER order.
type x500Name [][]x500AVA

// parseX500Name parses a DER encoded distinguished name keeping the tags of the values, as Java's X500Name does
// (AVA in sun.security.x509). Like Java, it does not check the content of string values, which Go's x509 parser
// does (see goParsesName): Java decodes them with replacement characters. It rejects an attribute with data
// after its value and a BMPString with a surrogate, which Java rejects and Go's parser accepts.
func parseX500Name(der []byte) (x500Name, error) {
	input := cryptobyte.String(der)
	var rdns cryptobyte.String
	if !input.ReadASN1(&rdns, cryptobyteasn1.SEQUENCE) || !input.Empty() {
		return nil, errors.New("malformed distinguished name")
	}
	var name x500Name
	for !rdns.Empty() {
		var set cryptobyte.String
		if !rdns.ReadASN1(&set, cryptobyteasn1.SET) {
			return nil, errors.New("malformed relative distinguished name")
		}
		rdn := make([]x500AVA, 0, 1)
		for !set.Empty() {
			ava, err := parseX500AVA(&set)
			if err != nil {
				return nil, err
			}
			rdn = append(rdn, ava)
		}
		name = append(name, rdn)
	}
	return name, nil
}

func parseX500AVA(set *cryptobyte.String) (x500AVA, error) {
	var atv, content cryptobyte.String
	var ava x500AVA
	if !set.ReadASN1(&atv, cryptobyteasn1.SEQUENCE) {
		return x500AVA{}, errors.New("malformed attribute type and value")
	}
	var ok bool
	if ava.oid, ok = readJavaOID(&atv); !ok {
		return x500AVA{}, errors.New("malformed attribute type and value")
	}
	var element cryptobyte.String
	if !atv.ReadAnyASN1Element(&element, &ava.tag) {
		return x500AVA{}, errors.New("malformed attribute value")
	}
	if !atv.Empty() {
		return x500AVA{}, errors.New("data after attribute value")
	}
	var tag cryptobyteasn1.Tag
	if value := element; !value.ReadAnyASN1(&content, &tag) {
		return x500AVA{}, errors.New("malformed attribute value")
	}
	ava.element, ava.content = element, content
	// Java's AVA rejects a BMPString that decodes to a surrogate (DerValue.validateBMPString). Go's x509 parser
	// accepts surrogate pairs in names.
	const tagBMPString = 30
	if ava.tag == tagBMPString && slices.ContainsFunc(decodeJavaUTF16BE(content), func(u uint16) bool {
		return utf16.IsSurrogate(rune(u))
	}) {
		return x500AVA{}, errors.New("illegal character in BMPString")
	}
	return ava, nil
}

// isEmpty reports whether the name has no attributes, as Java's X500Name.isEmpty does.
func (n x500Name) isEmpty() bool {
	for _, rdn := range n {
		if len(rdn) != 0 {
			return false
		}
	}
	return true
}

// EqualX500Names reports whether two DER encoded distinguished names are equal as Java's X500Principal.equals
// compares them: the names must have the same number of RDNs, the RDNs the same number of attributes, and the
// canonical RFC 2253 forms must be equal (X500Name.equals). Names that do not parse are not equal.
func EqualX500Names(a, b []byte) bool {
	na, err := parseX500Name(a)
	if err != nil {
		return false
	}
	nb, err := parseX500Name(b)
	if err != nil {
		return false
	}
	if len(na) != len(nb) {
		return false
	}
	for i := range na {
		if len(na[i]) != len(nb[i]) {
			return false
		}
	}
	return na.canonical() == nb.canonical()
}

// canonical returns the canonical RFC 2253 form of the name as Java's X500Name.getRFC2253CanonicalName does:
// the RDNs in reverse order separated by commas, the attributes of an RDN sorted as AVAComparator sorts them
// and separated by plus signs.
func (n x500Name) canonical() string {
	parts := make([]string, 0, len(n))
	for _, rdn := range slices.Backward(n) {
		parts = append(parts, canonicalRDN(rdn))
	}
	return strings.Join(parts, ",")
}

func canonicalRDN(rdn []x500AVA) string {
	if len(rdn) == 1 {
		return rdn[0].canonical()
	}
	type entry struct {
		keyword   bool
		canonical string
	}
	entries := make([]entry, len(rdn))
	for i, ava := range rdn {
		_, keyword := rfc2253Keyword(ava.oid)
		entries[i] = entry{keyword: keyword, canonical: ava.canonical()}
	}
	// Attributes with an RFC 2253 keyword come first. Within each group, the canonical forms are compared as
	// Java strings, by UTF-16 code units. The sort is stable, as Java's is, although the order of equal
	// attributes cannot change the result.
	slices.SortStableFunc(entries, func(x, y entry) int {
		switch {
		case x.keyword == y.keyword:
			return compareUTF16(x.canonical, y.canonical)
		case x.keyword:
			return -1
		default:
			return 1
		}
	})
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = e.canonical
	}
	return strings.Join(parts, "+")
}

// compareUTF16 compares two strings as Java's String.compareTo does, by UTF-16 code units.
func compareUTF16(a, b string) int {
	return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b)))
}

// rfc2253Keyword returns the keyword of an attribute type in RFC 2253 output (AVAKeyword in sun.security.x509).
// Other types are written as dotted OIDs.
func rfc2253Keyword(oid string) (string, bool) {
	switch oid {
	case "2.5.4.3":
		return "CN", true
	case "2.5.4.6":
		return "C", true
	case "2.5.4.7":
		return "L", true
	case "2.5.4.8":
		return "ST", true
	case "2.5.4.10":
		return "O", true
	case "2.5.4.11":
		return "OU", true
	case "2.5.4.9":
		return "STREET", true
	case "0.9.2342.19200300.100.1.25":
		return "DC", true
	case "0.9.2342.19200300.100.1.1":
		return "UID", true
	default:
		return oid, false
	}
}

// canonical returns the canonical RFC 2253 form of the attribute as Java's AVA.toRFC2253CanonicalString does.
func (a x500AVA) canonical() string {
	var sb strings.Builder
	keyword, ok := rfc2253Keyword(a.oid)
	sb.WriteString(keyword)
	sb.WriteByte('=')
	switch {
	case !ok, a.tag != cryptobyteasn1.Tag(asn1.TagPrintableString) && a.tag != cryptobyteasn1.UTF8String:
		// Types without a keyword and values other than PrintableString and UTF8String are written as
		// the hexadecimal DER encoding of the value.
		sb.WriteByte('#')
		sb.WriteString(hex.EncodeToString(a.element))
	default:
		sb.WriteString(canonicalStringValue(a.decodeString()))
	}
	return javaCanonicalCase(sb.String())
}

// decodeString decodes a PrintableString or a UTF8String as Java's DerValue.getAsString does (see
// javaStringValue): a PrintableString as US-ASCII and a UTF8String as UTF-8, with replacement characters. Java's
// decoders do not produce unpaired surrogates, so the result is valid UTF-8.
func (a x500AVA) decodeString() string {
	units, _ := a.javaStringValue()
	return string(utf16.Decode(units))
}

// canonicalStringValue escapes the special characters of a string value and collapses runs of spaces, then trims
// the result, as Java's AVA.toRFC2253CanonicalString does before changing the letter case.
func canonicalStringValue(value string) string {
	const escapees = ",+<>;\"\\"
	var sb strings.Builder
	previousWhite := false
	first := true
	for _, c := range value {
		leadingHash := first && c == '#'
		first = false
		special := strings.ContainsRune(escapees, c)
		if !isJavaPrintableStringChar(c) && !special && !leadingHash {
			previousWhite = false
			sb.WriteRune(c)
			continue
		}
		if leadingHash || special {
			sb.WriteByte('\\')
		}
		// Among the characters handled here, only the space is a whitespace character.
		if c != ' ' {
			previousWhite = false
			sb.WriteRune(c)
			continue
		}
		if !previousWhite {
			previousWhite = true
			sb.WriteRune(c)
		}
	}
	return javaTrim(sb.String())
}

// isJavaPrintableStringChar reports whether the character is allowed in a PrintableString by Java
// (DerValue.isPrintableStringChar).
func isJavaPrintableStringChar(c rune) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		strings.ContainsRune(" '()+,-./:=?", c)
}

// javaTrim removes the leading and trailing characters up to and including the space, as Java's String.trim does.
func javaTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
}

// unicode15 is the set of code points assigned in Unicode 15.0, the Unicode version of Java 21. Go uses newer
// Unicode tables. Java 21 leaves the other code points unchanged and treats them as uncased starters.
var unicode15 = rangetable.Assigned("15.0.0") //nolint:gochecknoglobals // Read-only table, built once.

// javaCanonicalCase converts the string as Java's AVA.toRFC2253CanonicalString does at its end:
// toUpperCase(Locale.US), toLowerCase(Locale.US), then Unicode normalization form NFKD.
func javaCanonicalCase(s string) string {
	return javaNFKD(javaLowerCase(JavaUpperCase(s)))
}

// JavaUpperCase is Java 21's String.toUpperCase(Locale.US), which equals toUpperCase(Locale.ROOT): only the
// Turkish, Azerbaijani and Lithuanian locales change upper-casing. It maps every code point on its own and, unlike
// strings.ToUpper, applies the full case mappings, so "ß" becomes "SS" and "ﬀ" becomes "FF". A code point that Go
// maps to a code point not assigned in Unicode 15.0 is a case pair added later, and Java leaves it as it is.
// Invalid UTF-8 bytes become U+FFFD.
func JavaUpperCase(s string) string {
	upper := cases.Upper(language.Und)
	var sb strings.Builder
	for _, r := range s {
		if r < utf8.RuneSelf {
			sb.WriteRune(unicode.ToUpper(r))
			continue
		}
		if !unicode.Is(unicode15, r) {
			sb.WriteRune(r)
			continue
		}
		u := upper.String(string(r))
		if !isUnicode15(u) {
			u = string(r)
		}
		sb.WriteString(u)
	}
	return sb.String()
}

// javaLowerCase is Java 21's String.toLowerCase(Locale.US). Every code point is mapped on its own, except
// GREEK CAPITAL LETTER SIGMA, which becomes the final sigma if ConditionalSpecialCasing.isFinalCased says so.
// That decision uses Java's word break iterator over the whole string.
func javaLowerCase(s string) string {
	const (
		capitalSigma = '\u03a3'
		smallSigma   = '\u03c3'
		finalSigma   = '\u03c2'
	)
	lower := cases.Lower(language.Und)
	var sb strings.Builder
	var breaker *javaWordBreaker // Made when the first capital sigma is found.
	index := 0                   // The UTF-16 index of the code point.
	for _, r := range s {
		switch {
		case r < utf8.RuneSelf:
			sb.WriteRune(unicode.ToLower(r))
		case r == capitalSigma:
			if breaker == nil {
				breaker = newJavaWordBreaker(utf16.Encode([]rune(s)))
			}
			if breaker.isFinalCased(index) {
				sb.WriteRune(finalSigma)
			} else {
				sb.WriteRune(smallSigma)
			}
		case !unicode.Is(unicode15, r):
			sb.WriteRune(r)
		default:
			sb.WriteString(lower.String(string(r)))
		}
		index += utf16.RuneLen(r)
	}
	return sb.String()
}

// javaNFKD normalizes the string to NFKD as Java 21 does. The code points not assigned in Unicode 15.0 are
// starters without a decomposition for Java, so they are copied, and the parts between them are normalized
// separately.
func javaNFKD(s string) string {
	var sb strings.Builder
	start := 0
	for i, r := range s {
		if unicode.Is(unicode15, r) {
			continue
		}
		sb.WriteString(norm.NFKD.String(s[start:i]))
		sb.WriteRune(r)
		start = i + utf8.RuneLen(r)
	}
	sb.WriteString(norm.NFKD.String(s[start:]))
	return sb.String()
}

func isUnicode15(s string) bool {
	for _, r := range s {
		if !unicode.Is(unicode15, r) {
			return false
		}
	}
	return true
}

// isJavaCased is ConditionalSpecialCasing.isCased of JDK 21: the letters of general category Lu, Ll or Lt in
// Unicode 15.0, and a list of Other_Lowercase and Other_Uppercase characters.
func isJavaCased(c int) bool {
	const latinLetterPharyngealVoicedFricative = 0x295 // Ll in Unicode 15.0, Lo since Unicode 16.0.
	switch {
	case c == latinLetterPharyngealVoicedFricative:
		return true
	case c < 0 || c > unicode.MaxRune || !unicode.Is(unicode15, rune(c)):
		return false
	case unicode.In(rune(c), unicode.Lu, unicode.Ll, unicode.Lt):
		return true
	}
	return 0x2b0 <= c && c <= 0x2b8 || // MODIFIER LETTER SMALL H..MODIFIER LETTER SMALL Y
		0x2c0 <= c && c <= 0x2c1 || // MODIFIER LETTER GLOTTAL STOP..MODIFIER LETTER REVERSED GLOTTAL STOP
		0x2e0 <= c && c <= 0x2e4 || // MODIFIER LETTER SMALL GAMMA..MODIFIER LETTER SMALL REVERSED GLOTTAL STOP
		c == 0x345 || // COMBINING GREEK YPOGEGRAMMENI
		c == 0x37a || // GREEK YPOGEGRAMMENI
		0x1d2c <= c && c <= 0x1d61 || // MODIFIER LETTER CAPITAL A..MODIFIER LETTER SMALL CHI
		0x2160 <= c && c <= 0x217f || // ROMAN NUMERAL ONE..SMALL ROMAN NUMERAL ONE THOUSAND
		0x24b6 <= c && c <= 0x24e9 // CIRCLED LATIN CAPITAL LETTER A..CIRCLED LATIN SMALL LETTER Z
}

// javaString returns the name as JDK 21 prints it with X500Name.toString: the RDNs in reverse order separated by
// ", ", the attributes of an RDN in DER order separated by " + ". Java keeps the entries of a CRL in a TreeMap
// ordered by this string of the certificate issuer and the serial number, so a revoked certificate is found
// only if this string is equal, which is stricter than X500Principal.equals.
func (n x500Name) javaString() []uint16 {
	var r []uint16
	for i, rdn := range slices.Backward(n) {
		if i != len(n)-1 {
			r = appendASCII(r, ", ")
		}
		for j, ava := range rdn {
			if j != 0 {
				r = appendASCII(r, " + ")
			}
			r = append(r, ava.javaString()...)
		}
	}
	return r
}

// appendASCII appends the bytes of an ASCII string as UTF-16 code units.
func appendASCII(dst []uint16, s string) []uint16 {
	for i := range len(s) {
		dst = append(dst, uint16(s[i]))
	}
	return dst
}

// javaDefaultKeyword returns the keyword of an attribute type in Java's default output (AVAKeyword with the
// DEFAULT standard, where a later registration of an OID replaces an earlier one). Other types are written as
// "OID." and the dotted OID.
func javaDefaultKeyword(oid string) string {
	switch oid {
	case "2.5.4.3":
		return "CN"
	case "2.5.4.6":
		return "C"
	case "2.5.4.7":
		return "L"
	case "2.5.4.8":
		return "ST"
	case "2.5.4.10":
		return "O"
	case "2.5.4.11":
		return "OU"
	case "2.5.4.12":
		return "T"
	case "1.3.6.1.4.1.42.2.11.2.1":
		return "IP"
	case "2.5.4.9":
		return "STREET"
	case "0.9.2342.19200300.100.1.25":
		return "DC"
	case "2.5.4.46":
		return "DNQ"
	case "2.5.4.4":
		return "SURNAME"
	case "2.5.4.42":
		return "GIVENNAME"
	case "2.5.4.43":
		return "INITIALS"
	case "2.5.4.44":
		return "GENERATION"
	case "1.2.840.113549.1.9.1":
		return "EMAILADDRESS"
	case "0.9.2342.19200300.100.1.1":
		return "UID"
	case "2.5.4.5":
		return "SERIALNUMBER"
	default:
		return "OID." + oid
	}
}

// javaString returns the attribute as Java's AVA.toString prints it (toKeywordValueString). String values are
// quoted if they hold a special character, start or end with a space or a newline, or hold two of them in a row;
// '"' and '\' are escaped. Values of other types are written as '#' and the hexadecimal DER encoding.
func (a x500AVA) javaString() []uint16 {
	r := appendASCII(nil, javaDefaultKeyword(a.oid)+"=")
	units, ok := a.javaStringValue()
	if !ok {
		return appendASCII(r, "#"+hex.EncodeToString(a.element))
	}
	n := len(units)
	alreadyQuoted := n > 1 && units[0] == '"' && units[n-1] == '"'
	value, quoteNeeded := escapeJavaValue(units, alreadyQuoted)
	if !alreadyQuoted && quoteNeeded {
		r = append(r, '"')
		r = append(r, value...)
		return append(r, '"')
	}
	return append(r, value...)
}

func isJavaWhite(c uint16) bool { return c == ' ' || c == '\n' }

// escapeJavaValue escapes '"' and '\' in the value as AVA.toKeywordValueString does and reports whether the value
// needs quotes. The first and last characters of an already quoted value are kept as they are.
func escapeJavaValue(units []uint16, alreadyQuoted bool) ([]uint16, bool) {
	e := javaValueEscaper{buf: make([]uint16, 0, len(units))}
	for i, c := range units {
		if alreadyQuoted && (i == 0 || i == len(units)-1) {
			e.buf = append(e.buf, c)
			continue
		}
		e.add(c, i == 0)
	}
	if len(e.buf) > 0 && isJavaWhite(e.buf[len(e.buf)-1]) {
		e.quoteNeeded = true
	}
	return e.buf, e.quoteNeeded
}

type javaValueEscaper struct {
	buf           []uint16
	quoteNeeded   bool
	previousWhite bool
}

func (e *javaValueEscaper) add(c uint16, first bool) {
	const escapees = ",+=\n<>#;\\\""
	special := c < utf8.RuneSelf && strings.ContainsRune(escapees, rune(c))
	if !special && (c >= utf8.RuneSelf || !isJavaPrintableStringChar(rune(c))) {
		e.previousWhite = false
		e.buf = append(e.buf, c)
		return
	}
	if special || (first && isJavaWhite(c)) {
		e.quoteNeeded = true
	}
	switch {
	case !isJavaWhite(c):
		if c == '"' || c == '\\' {
			e.buf = append(e.buf, '\\')
		}
		e.previousWhite = false
	case e.previousWhite:
		e.quoteNeeded = true // Two whitespace characters in a row.
	default:
		e.previousWhite = true
	}
	e.buf = append(e.buf, c)
}

// javaStringValue decodes the value as Java's DerValue.getAsString does, to UTF-16 code units. It reports false
// for the types that Java does not read as strings.
func (a x500AVA) javaStringValue() ([]uint16, bool) {
	const (
		tagT61String       = 20
		tagGeneralString   = 27
		tagUniversalString = 28
		tagBMPString       = 30
	)
	switch tag := a.tag; {
	case tag == cryptobyteasn1.UTF8String:
		return decodeJavaUTF8(a.content), true
	case tag == cryptobyteasn1.Tag(asn1.TagPrintableString), tag == cryptobyteasn1.IA5String, tag == tagGeneralString:
		units := make([]uint16, len(a.content))
		for i, b := range a.content {
			units[i] = uint16(b)
			if b >= utf8.RuneSelf {
				units[i] = utf8.RuneError
			}
		}
		return units, true
	case tag == tagT61String:
		units := make([]uint16, len(a.content))
		for i, b := range a.content {
			units[i] = uint16(b)
		}
		return units, true
	case tag == tagBMPString:
		return decodeJavaUTF16BE(a.content), true
	case tag == tagUniversalString:
		return decodeJavaUTF32BE(a.content), true
	default:
		return nil, false
	}
}

const (
	utf16HighSurrogateMin = 0xd800
	utf16LowSurrogateMin  = 0xdc00
	utf16SurrogateMax     = 0xdfff
	maxBMPCodePoint       = 0xffff
)

func isHighSurrogate[T uint16 | int](c T) bool {
	return utf16HighSurrogateMin <= c && c < utf16LowSurrogateMin
}

func isLowSurrogate[T uint16 | int](c T) bool {
	return utf16LowSurrogateMin <= c && c <= utf16SurrogateMax
}

// decodeJavaUTF16BE decodes as Java's UTF_16BE charset does with replacement: a high surrogate not followed by a
// low one is replaced together with the next unit, an unpaired low surrogate alone, and leftover bytes at the end
// with one replacement character.
func decodeJavaUTF16BE(b []byte) []uint16 {
	const unitSize = 2
	var r []uint16
	for len(b) >= unitSize {
		c := binary.BigEndian.Uint16(b)
		switch {
		case isHighSurrogate(c):
			if len(b) < 2*unitSize {
				return append(r, utf8.RuneError)
			}
			if c2 := binary.BigEndian.Uint16(b[unitSize:]); isLowSurrogate(c2) {
				r = append(r, c, c2)
			} else {
				r = append(r, utf8.RuneError)
			}
			b = b[2*unitSize:]
			continue
		case isLowSurrogate(c):
			r = append(r, utf8.RuneError)
		default:
			r = append(r, c)
		}
		b = b[unitSize:]
	}
	if len(b) > 0 {
		r = append(r, utf8.RuneError)
	}
	return r
}

// decodeJavaUTF32BE decodes as Java's UTF_32BE charset does with replacement. Surrogate code points are kept as
// single UTF-16 units, as Java keeps them.
func decodeJavaUTF32BE(b []byte) []uint16 {
	const unitSize = 4
	var r []uint16
	for len(b) >= unitSize {
		cp := binary.BigEndian.Uint32(b)
		switch {
		case cp <= maxBMPCodePoint:
			r = append(r, uint16(cp))
		case cp <= unicode.MaxRune:
			r = append(r, utf16.Encode([]rune{rune(cp)})...)
		default:
			r = append(r, utf8.RuneError)
		}
		b = b[unitSize:]
	}
	if len(b) > 0 {
		r = append(r, utf8.RuneError)
	}
	return r
}

// javaX500String returns the DER encoded name as Java's X500Name.toString prints it, as UTF-16 code units.
// Unpaired surrogates, which a Java string may hold, are kept.
func javaX500String(der []byte) ([]uint16, error) {
	n, err := parseX500Name(der)
	if err != nil {
		return nil, err
	}
	return n.javaString(), nil
}

// decodeJavaUTF8 decodes as JDK 21's String does for UTF-8 with replacement (String.decodeUTF8_UTF16): each
// ill-formed sequence is replaced by one U+FFFD, consuming the bytes that Java's malformed3 and malformed4 count.
func decodeJavaUTF8(src []byte) []uint16 {
	d := javaUTF8Decoder{src: src, dst: make([]uint16, 0, len(src))}
	for d.sp < len(d.src) && d.step() {
	}
	return d.dst
}

const (
	utf8ContinuationMask = 0xc0 // The high bits of a byte that tell a continuation byte, 10xxxxxx.
	utf8Continuation     = 0x80
	utf8PayloadMask      = 0x3f
	utf8Lead2Min         = 0xc2 // 0xc0 and 0xc1 would only start overlong forms.
	utf8Lead3Min         = 0xe0
	utf8Lead4Min         = 0xf0
	utf8Lead4JavaMax     = 0xf7 // Java takes 0xf5 to 0xf7 as lead bytes of invalid four-byte forms.
	utf8Lead4ValidMax    = 0xf4
	utf8Lead4Bits        = 0x07
	utf8Lead3Bits        = 0x0f
	utf8Lead2Bits        = 0x1f
	utf8PayloadBits      = 6
	utf8Payload2Bits     = 2 * utf8PayloadBits
	utf8Payload3Bits     = 3 * utf8PayloadBits
	utf8Lead3Overlong    = 0xe0 // With b2&0xe0 == 0x80, the form is overlong.
	utf8Lead3OverMask    = 0xe0
	utf8Lead4F0Min       = 0x90 // After 0xf0, the second byte is 0x90 to 0xbf.
	utf8Lead4F0Max       = 0xbf
	utf8Lead4F4Mask      = 0xf0 // After 0xf4, the second byte is 0x80 to 0x8f.
)

type javaUTF8Decoder struct {
	src []byte
	sp  int
	dst []uint16
}

func isJavaNotContinuation(b byte) bool { return b&utf8ContinuationMask != utf8Continuation }

// step decodes one sequence and reports whether decoding continues.
func (d *javaUTF8Decoder) step() bool {
	b1 := d.src[d.sp]
	d.sp++
	switch {
	case b1 < utf8.RuneSelf:
		d.dst = append(d.dst, uint16(b1))
		return true
	case utf8Lead2Min <= b1 && b1 < utf8Lead3Min:
		return d.decode2(b1)
	case utf8Lead3Min <= b1 && b1 < utf8Lead4Min:
		return d.decode3(b1)
	case utf8Lead4Min <= b1 && b1 <= utf8Lead4JavaMax:
		return d.decode4(b1)
	default:
		d.dst = append(d.dst, utf8.RuneError)
		return true
	}
}

func (d *javaUTF8Decoder) decode2(b1 byte) bool {
	if d.sp >= len(d.src) {
		d.dst = append(d.dst, utf8.RuneError)
		return false
	}
	b2 := d.src[d.sp]
	if isJavaNotContinuation(b2) {
		d.dst = append(d.dst, utf8.RuneError)
		return true
	}
	d.sp++
	d.dst = append(d.dst, uint16(b1&utf8Lead2Bits)<<utf8PayloadBits|uint16(b2&utf8PayloadMask))
	return true
}

func isJavaMalformed3x2(b1, b2 byte) bool {
	return (b1 == utf8Lead3Overlong && b2&utf8Lead3OverMask == utf8Continuation) || isJavaNotContinuation(b2)
}

func (d *javaUTF8Decoder) decode3(b1 byte) bool {
	if d.sp+1 < len(d.src) {
		b2, b3 := d.src[d.sp], d.src[d.sp+1]
		if isJavaMalformed3x2(b1, b2) || isJavaNotContinuation(b3) {
			d.dst = append(d.dst, utf8.RuneError)
			if !isJavaMalformed3x2(b1, b2) { // malformed3 consumes the second byte as well.
				d.sp++
			}
			return true
		}
		d.sp += 2
		c := uint16(b1&utf8Lead3Bits)<<utf8Payload2Bits | uint16(b2&utf8PayloadMask)<<utf8PayloadBits |
			uint16(b3&utf8PayloadMask)
		if utf16.IsSurrogate(rune(c)) {
			c = utf8.RuneError
		}
		d.dst = append(d.dst, c)
		return true
	}
	d.dst = append(d.dst, utf8.RuneError)
	return d.sp < len(d.src) && isJavaMalformed3x2(b1, d.src[d.sp])
}

func isJavaMalformed4x2(b1, b2 byte) bool {
	return (b1 == utf8Lead4Min && (b2 < utf8Lead4F0Min || b2 > utf8Lead4F0Max)) ||
		(b1 == utf8Lead4ValidMax && b2&utf8Lead4F4Mask != utf8Continuation) || isJavaNotContinuation(b2)
}

func (d *javaUTF8Decoder) decode4(b1 byte) bool {
	if d.sp+2 < len(d.src) {
		b2, b3, b4 := d.src[d.sp], d.src[d.sp+1], d.src[d.sp+2]
		uc := rune(b1&utf8Lead4Bits)<<utf8Payload3Bits | rune(b2&utf8PayloadMask)<<utf8Payload2Bits |
			rune(b3&utf8PayloadMask)<<utf8PayloadBits | rune(b4&utf8PayloadMask)
		malformed := isJavaNotContinuation(b2) || isJavaNotContinuation(b3) || isJavaNotContinuation(b4)
		if malformed || uc < minSupplementaryCodePoint || uc > unicode.MaxRune {
			d.dst = append(d.dst, utf8.RuneError)
			switch { // malformed4: the bytes after the lead byte that are consumed with it.
			case b1 > utf8Lead4ValidMax || isJavaMalformed4x2(b1, b2):
			case isJavaNotContinuation(b3):
				d.sp++
			default:
				d.sp += 2
			}
			return true
		}
		d.sp += 3
		d.dst = append(d.dst, utf16.Encode([]rune{uc})...)
		return true
	}
	d.dst = append(d.dst, utf8.RuneError)
	if b1 > utf8Lead4ValidMax || d.sp < len(d.src) && isJavaMalformed4x2(b1, d.src[d.sp]) {
		return true
	}
	d.sp++
	return d.sp < len(d.src) && isJavaNotContinuation(d.src[d.sp])
}
