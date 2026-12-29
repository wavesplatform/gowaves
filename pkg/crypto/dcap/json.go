package dcap

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// The reader below reproduces the Jackson configuration of Scala DcapCollateralMetadata.readJson:
// strict UTF-8 decoding of the whole input, STRICT_DUPLICATE_DETECTION, FAIL_ON_TRAILING_TOKENS,
// maxNestingDepth 32 and maxNumberLength 32, everything else at Jackson defaults (no comments, no single quotes,
// no unquoted names, no trailing commas, no NaN, no leading zeros or plus signs).
// Package encoding/json must not be used instead: it accepts duplicate keys and has no limits.

const (
	jsonMaxDepth        = 32 // Jackson maxNestingDepth: 32 nested arrays or objects are accepted, 33 rejected.
	jsonMaxNumberDigits = 32 // Jackson maxNumberLength: integer, fraction and exponent digits together.
	jsonHexDigitBits    = 4
	hexLetterValue      = 10 // Value of the hex digit 'a'.
	decimalBase         = 10
	jsonUnicodeEscape   = 6 // Length of \uXXXX.
)

var errInvalidJSON = errors.New("invalid DCAP JSON")

type jsonKind byte

const (
	jsonMissing jsonKind = iota // Jackson MissingNode: empty input or an absent member.
	jsonNull
	jsonBool
	jsonNumber
	jsonString
	jsonArray
	jsonObject
)

type jsonMember struct {
	name  string
	value *jsonValue
}

// jsonValue is a node of the value tree. A nil *jsonValue is the missing value.
//
// Strings are stored in WTF-8: valid surrogate pairs are combined into one code point and lone surrogates are
// encoded as three bytes each, so two strings are equal exactly when the Java strings Jackson builds are equal.
// Numbers keep their source text.
type jsonValue struct {
	kind    jsonKind
	boolean bool
	text    string
	items   []*jsonValue
	members []jsonMember
}

// parseJSON reads a whole document. Empty input or input of whitespace only gives the missing value, as Jackson's
// ObjectMapper.readTree does.
func parseJSON(data []byte) (*jsonValue, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: invalid UTF-8", errInvalidJSON)
	}
	p := &jsonParser{data: data}
	p.skipWhitespace()
	if p.pos == len(p.data) {
		return &jsonValue{kind: jsonMissing}, nil
	}
	v, err := p.value()
	if err != nil {
		return nil, err
	}
	p.skipWhitespace()
	if p.pos != len(p.data) {
		return nil, p.fail("trailing content")
	}
	return v, nil
}

type jsonParser struct {
	data  []byte
	pos   int
	depth int
}

func (p *jsonParser) fail(msg string) error {
	return fmt.Errorf("%w: %s at offset %d", errInvalidJSON, msg, p.pos)
}

// peek returns the current byte or -1 at the end of input.
func (p *jsonParser) peek() int {
	if p.pos >= len(p.data) {
		return -1
	}
	return int(p.data[p.pos])
}

// skipWhitespace skips the four whitespace characters of JSON; Jackson rejects any other.
func (p *jsonParser) skipWhitespace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *jsonParser) value() (*jsonValue, error) {
	switch c := p.peek(); {
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == '"':
		s, err := p.string()
		if err != nil {
			return nil, err
		}
		return &jsonValue{kind: jsonString, text: s}, nil
	case c == 't':
		return p.literal("true", &jsonValue{kind: jsonBool, boolean: true})
	case c == 'f':
		return p.literal("false", &jsonValue{kind: jsonBool})
	case c == 'n':
		return p.literal("null", &jsonValue{kind: jsonNull})
	case c == '-' || isDigit(c):
		return p.number()
	case c < 0:
		return nil, p.fail("unexpected end of input")
	default:
		return nil, p.fail("unexpected character")
	}
}

func (p *jsonParser) literal(word string, v *jsonValue) (*jsonValue, error) {
	if !bytes.HasPrefix(p.data[p.pos:], []byte(word)) {
		return nil, p.fail("invalid literal")
	}
	p.pos += len(word)
	return v, nil
}

func (p *jsonParser) enter() error {
	p.depth++
	if p.depth > jsonMaxDepth {
		return p.fail("nesting too deep")
	}
	p.pos++ // Opening bracket or brace.
	return nil
}

func (p *jsonParser) leave() {
	p.depth--
	p.pos++ // Closing bracket or brace.
}

func (p *jsonParser) array() (*jsonValue, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	v := &jsonValue{kind: jsonArray}
	p.skipWhitespace()
	if p.peek() == ']' {
		p.leave()
		return v, nil
	}
	for {
		p.skipWhitespace()
		item, err := p.value()
		if err != nil {
			return nil, err
		}
		v.items = append(v.items, item)
		p.skipWhitespace()
		switch p.peek() {
		case ',':
			p.pos++
		case ']':
			p.leave()
			return v, nil
		default:
			return nil, p.fail("expected ',' or ']'")
		}
	}
}

func (p *jsonParser) object() (*jsonValue, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	v := &jsonValue{kind: jsonObject}
	p.skipWhitespace()
	if p.peek() == '}' {
		p.leave()
		return v, nil
	}
	seen := make(map[string]struct{})
	for {
		p.skipWhitespace()
		if p.peek() != '"' {
			return nil, p.fail("expected a member name")
		}
		name, err := p.string()
		if err != nil {
			return nil, err
		}
		if _, ok := seen[name]; ok {
			return nil, p.fail("duplicate member name")
		}
		seen[name] = struct{}{}
		p.skipWhitespace()
		if p.peek() != ':' {
			return nil, p.fail("expected ':'")
		}
		p.pos++
		p.skipWhitespace()
		item, err := p.value()
		if err != nil {
			return nil, err
		}
		v.members = append(v.members, jsonMember{name: name, value: item})
		p.skipWhitespace()
		switch p.peek() {
		case ',':
			p.pos++
		case '}':
			p.leave()
			return v, nil
		default:
			return nil, p.fail("expected ',' or '}'")
		}
	}
}

// string reads a quoted string and returns it in WTF-8. The input is already known to be valid UTF-8.
func (p *jsonParser) string() (string, error) {
	p.pos++ // Opening quote.
	var b []byte
	for {
		c := p.peek()
		switch {
		case c < 0:
			return "", p.fail("unterminated string")
		case c == '"':
			p.pos++
			return string(b), nil
		case c == '\\':
			var err error
			if b, err = p.escape(b); err != nil {
				return "", err
			}
		case c < ' ':
			return "", p.fail("control character in string")
		default:
			b = append(b, p.data[p.pos])
			p.pos++
		}
	}
}

func (p *jsonParser) escape(b []byte) ([]byte, error) {
	p.pos++ // Backslash.
	c := p.peek()
	p.pos++
	switch c {
	case '"', '\\', '/':
		return append(b, byte(c)), nil
	case 'b':
		return append(b, '\b'), nil
	case 'f':
		return append(b, '\f'), nil
	case 'n':
		return append(b, '\n'), nil
	case 'r':
		return append(b, '\r'), nil
	case 't':
		return append(b, '\t'), nil
	case 'u':
		r, ok := hex4(p.data, p.pos)
		if !ok {
			return nil, p.fail("invalid unicode escape")
		}
		p.pos += jsonUnicodeEscape - 2
		if isHighSurrogate(r) && p.pos+jsonUnicodeEscape <= len(p.data) &&
			p.data[p.pos] == '\\' && p.data[p.pos+1] == 'u' {
			if low, lok := hex4(p.data, p.pos+2); lok {
				if c := utf16.DecodeRune(r, low); c != utf8.RuneError { // A low surrogate follows.
					p.pos += jsonUnicodeEscape
					return utf8.AppendRune(b, c), nil
				}
			}
		}
		return appendWTF8(b, r), nil
	default:
		p.pos--
		return nil, p.fail("invalid escape")
	}
}

// number checks the JSON number grammar, the leading zero rule and the length limit, and keeps the source text.
func (p *jsonParser) number() (*jsonValue, error) {
	start := p.pos
	if p.peek() == '-' {
		p.pos++
	}
	intStart := p.pos
	intDigits := p.digits()
	if intDigits == 0 {
		return nil, p.fail("invalid number")
	}
	if intDigits > 1 && p.data[intStart] == '0' {
		return nil, p.fail("leading zero")
	}
	var fracDigits, expDigits int
	if p.peek() == '.' {
		p.pos++
		if fracDigits = p.digits(); fracDigits == 0 {
			return nil, p.fail("invalid fraction")
		}
	}
	if c := p.peek(); c == 'e' || c == 'E' {
		p.pos++
		if c = p.peek(); c == '+' || c == '-' {
			p.pos++
		}
		if expDigits = p.digits(); expDigits == 0 {
			return nil, p.fail("invalid exponent")
		}
	}
	if intDigits+fracDigits+expDigits > jsonMaxNumberDigits {
		return nil, p.fail("number too long")
	}
	return &jsonValue{kind: jsonNumber, text: string(p.data[start:p.pos])}, nil
}

func (p *jsonParser) digits() int {
	n := 0
	for isDigit(p.peek()) {
		p.pos++
		n++
	}
	return n
}

func isDigit(c int) bool {
	return c >= '0' && c <= '9'
}

func hex4(data []byte, pos int) (rune, bool) {
	if pos+jsonUnicodeEscape-2 > len(data) {
		return 0, false
	}
	var r rune
	for _, c := range data[pos : pos+jsonUnicodeEscape-2] {
		var d byte
		switch {
		case c >= '0' && c <= '9':
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + hexLetterValue
		case c >= 'A' && c <= 'F':
			d = c - 'A' + hexLetterValue
		default:
			return 0, false
		}
		r = r<<jsonHexDigitBits | rune(d)
	}
	return r, true
}

const (
	surrogateMin    = 0xd800
	lowSurrogateMin = 0xdc00
	surrogateMax    = 0xdfff
	// surrogateShift moves a surrogate U+D800..U+DFFF to U+C800..U+CFFF. Both ranges are encoded with three bytes
	// that differ only in the lead byte: ED A0 80..ED BF BF and EC A0 80..EC BF BF.
	surrogateShift = 0x1000
	wtf8Size       = 3
)

func isHighSurrogate(r rune) bool {
	return r >= surrogateMin && r < lowSurrogateMin
}

// appendWTF8 appends a code point in UTF-8, encoding a lone surrogate as three bytes instead of U+FFFD.
func appendWTF8(b []byte, r rune) []byte {
	if r < surrogateMin || r > surrogateMax {
		return utf8.AppendRune(b, r)
	}
	b = utf8.AppendRune(b, r-surrogateShift)
	b[len(b)-wtf8Size]++ // EC to ED.
	return b
}

func (v *jsonValue) kindOf() jsonKind {
	if v == nil {
		return jsonMissing
	}
	return v.kind
}

func (v *jsonValue) isObject() bool {
	return v.kindOf() == jsonObject
}

func (v *jsonValue) isArray() bool {
	return v.kindOf() == jsonArray
}

func (v *jsonValue) isMissing() bool {
	return v.kindOf() == jsonMissing
}

// get returns the member with the given name, or the missing value if v is not an object or has no such member,
// as Jackson's JsonNode.path does. A member with the value null is returned as null, not as missing.
func (v *jsonValue) get(name string) *jsonValue {
	if !v.isObject() {
		return nil
	}
	for _, m := range v.members {
		if m.name == name {
			return m.value
		}
	}
	return nil
}

// size returns the number of members of an object or items of an array, and 0 for other values,
// as Jackson's JsonNode.size does.
func (v *jsonValue) size() int {
	switch v.kindOf() {
	case jsonObject:
		return len(v.members)
	case jsonArray:
		return len(v.items)
	case jsonMissing, jsonNull, jsonBool, jsonNumber, jsonString:
		return 0
	default:
		return 0
	}
}

// int64Value is Jackson's isIntegralNumber && canConvertToLong followed by longValue. A number is integral when
// its source text has no fraction and no exponent, so 1.0 and 1e2 are not integral, while -0 is the integer 0.
// The parser has already checked the number grammar.
func (v *jsonValue) int64Value() (int64, bool) {
	if v.kindOf() != jsonNumber || strings.ContainsAny(v.text, ".eE") {
		return 0, false
	}
	n, err := strconv.ParseInt(v.text, decimalBase, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// jsonText is DcapJson.text: the value must be a string.
func jsonText(v *jsonValue, name string) (string, error) {
	if v.kindOf() != jsonString {
		return "", fmt.Errorf("invalid DCAP %s", name)
	}
	return v.text, nil
}

// jsonInteger is DcapJson.integer: an integral number that fits in a Java Int and is not negative.
func jsonInteger(v *jsonValue, name string) (int, error) {
	n, ok := v.int64Value()
	if !ok || n < 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("invalid DCAP %s", name)
	}
	return int(n), nil
}

// jsonHex is DcapJson.hex: a string of hexadecimal digits of either case and of even length; empty is allowed.
func jsonHex(v *jsonValue, name string) ([]byte, error) {
	s, err := jsonText(v, name)
	if err != nil {
		return nil, err
	}
	if b, decErr := hex.DecodeString(s); decErr == nil {
		return b, nil
	}
	return nil, fmt.Errorf("invalid DCAP %s", name)
}

// jsonArrayItems is DcapJson.array: the value must be an array.
func jsonArrayItems(v *jsonValue, name string) ([]*jsonValue, error) {
	if !v.isArray() {
		return nil, fmt.Errorf("invalid DCAP %s", name)
	}
	return v.items, nil
}

// jsonOptionalArray is DcapJson.optionalArray: the missing value gives no items; null or any other non-array
// value is an error.
func jsonOptionalArray(v *jsonValue, name string) ([]*jsonValue, error) {
	if v.isMissing() {
		return nil, nil
	}
	return jsonArrayItems(v, name)
}

// jsonTCBLevel is Scala DcapJson.tcbLevel: the status must be one of valid, and the advisories, when present,
// must be an array of strings.
func jsonTCBLevel(v *jsonValue, valid tcbStatusSet) (TCBLevel, error) {
	name, err := jsonText(v.get("tcbStatus"), "tcbStatus")
	if err != nil {
		return TCBLevel{}, err
	}
	status, err := parseTCBStatus(name)
	if err != nil {
		return TCBLevel{}, err
	}
	if !valid.contains(status) {
		return TCBLevel{}, fmt.Errorf("unexpected TCB status %s", name)
	}
	items, err := jsonOptionalArray(v.get("advisoryIDs"), "advisoryIDs")
	if err != nil {
		return TCBLevel{}, err
	}
	advisories := make([]string, 0, len(items))
	for _, item := range items {
		id, tErr := jsonText(item, "advisory ID")
		if tErr != nil {
			return TCBLevel{}, tErr
		}
		advisories = append(advisories, id)
	}
	return TCBLevel{AdvisoryIDs: advisories, Status: status}, nil
}

// masked is Scala DcapJson.masked: the byte-wise AND of value and mask, as long as the shorter of the two.
func masked(value, mask []byte) []byte {
	n := min(len(value), len(mask))
	r := slices.Clone(value[:n])
	for i, m := range mask[:n] {
		r[i] &= m
	}
	return r
}
