package dcap

import (
	"errors"
	"fmt"
)

// BER identifier and length octets.
const (
	berConstructed      = 0x20
	berClassMask        = 0xc0
	berContextSpecific  = 0x80
	berHighTagNumber    = 0x1f
	berIndefiniteLength = 0x80
)

// Universal tag numbers that BouncyCastle's ASN1InputStream builds.
const (
	bcTagBoolean          = 1
	bcTagInteger          = 2
	bcTagBitString        = 3
	bcTagOctetString      = 4
	bcTagNull             = 5
	bcTagOID              = 6
	bcTagObjectDescriptor = 7
	bcTagExternal         = 8
	bcTagEnumerated       = 10
	bcTagUTF8String       = 12
	bcTagRelativeOID      = 13
	bcTagSequence         = 16
	bcTagSet              = 17
	bcTagNumericString    = 18
	bcTagPrintableString  = 19
	bcTagT61String        = 20
	bcTagVideotexString   = 21
	bcTagIA5String        = 22
	bcTagUTCTime          = 23
	bcTagGeneralizedTime  = 24
	bcTagGraphicString    = 25
	bcTagVisibleString    = 26
	bcTagGeneralString    = 27
	bcTagUniversalString  = 28
	bcTagBMPString        = 30
)

// bcMaxOIDContents is MAX_CONTENTS_LENGTH of BouncyCastle's ASN1ObjectIdentifier and ASN1RelativeOID.
const bcMaxOIDContents = 4096

// bcElement is an ASN.1 element as BouncyCastle's ASN1InputStream builds it with lazy evaluation off.
type bcElement struct {
	content     []byte       // Contents octets of a primitive element.
	children    []*bcElement // Elements inside a constructed element.
	tagNo       int
	class       byte
	constructed bool
}

func (e *bcElement) isUniversal(tagNo int) bool {
	return e.class == 0 && e.tagNo == tagNo
}

func (e *bcElement) isTagged() bool {
	return e.class != 0
}

// octets returns the value of an OCTET STRING: the contents of a primitive one or, as BEROctetString does, the
// octets of the nested strings of a constructed one.
func (e *bcElement) octets() []byte {
	if !e.constructed {
		return e.content
	}
	var b []byte
	for _, c := range e.children {
		b = append(b, c.octets()...)
	}
	return b
}

// bitStringPadBits returns the number of unused bits of a BIT STRING that has passed checkBC: the first octet
// of a primitive one, or that of the last nested string of a constructed one.
func (e *bcElement) bitStringPadBits() byte {
	if !e.constructed {
		return e.content[0]
	}
	if len(e.children) == 0 {
		return 0
	}
	return e.children[len(e.children)-1].bitStringPadBits()
}

// bcMaxDepth is the default nesting limit of BouncyCastle 1.87 (StreamUtil.findDepth).
const bcMaxDepth = 64

// parseBCElement parses data as ASN1Primitive.fromByteArray of BouncyCastle 1.87, the version Scala uses, does:
// exactly one element, BER allowed, with every nested element checked as ASN1InputStream builds it.
func parseBCElement(data []byte) (*bcElement, error) {
	if len(data) == 0 {
		return nil, errors.New("no ASN.1 object")
	}
	p := bcParser{data: data}
	e, err := p.element(bcMaxDepth, false)
	if err != nil {
		return nil, err
	}
	if p.pos != len(data) {
		return nil, errors.New("extra data detected in stream")
	}
	return e, nil
}

type bcParser struct {
	data []byte
	pos  int
}

func (p *bcParser) next() (byte, bool) {
	if p.pos >= len(p.data) {
		return 0, false
	}
	b := p.data[p.pos]
	p.pos++
	return b, true
}

// bcDescend is StreamUtil.decrementDepth: one more level of nesting within the remaining depth.
func bcDescend(depth int) (int, error) {
	if depth <= 0 {
		return 0, errors.New("maximum nested construction level reached")
	}
	return depth - 1, nil
}

// element reads one element with the given remaining depth. The caller makes sure that at least one byte is
// left. BouncyCastle reads the content of an indefinite length with ASN1StreamParser, which counts the depth in
// another way than ASN1InputStream: stream tells which of them reads the element. ASN1InputStream takes a level
// for each constructed element with content; ASN1StreamParser takes one for each element that is not a
// primitive of the universal class, even if it is empty. Both take one for an indefinite length.
func (p *bcParser) element(depth int, stream bool) (*bcElement, error) {
	tag, _ := p.next()
	tagNo, err := p.tagNumber(tag)
	if err != nil {
		return nil, err
	}
	length, indefinite, err := p.length()
	if err != nil {
		return nil, err
	}
	e := &bcElement{class: tag & berClassMask, tagNo: tagNo, constructed: tag&berConstructed != 0}
	if indefinite {
		err = p.indefiniteElement(e, depth)
	} else {
		err = p.definiteElement(e, length, depth, stream)
	}
	if err != nil {
		return nil, err
	}
	if cErr := e.checkBC(); cErr != nil {
		return nil, cErr
	}
	return e, nil
}

func (p *bcParser) indefiniteElement(e *bcElement, depth int) error {
	if !e.constructed {
		return errors.New("indefinite-length primitive encoding encountered")
	}
	childDepth, err := bcDescend(depth)
	if err != nil {
		return err
	}
	e.children, err = p.indefiniteContent(childDepth)
	return err
}

func (p *bcParser) definiteElement(e *bcElement, length, depth int, stream bool) error {
	if len(p.data)-p.pos < length {
		return fmt.Errorf("DEF length %d object truncated", length)
	}
	content := p.data[p.pos : p.pos+length : p.pos+length]
	p.pos += length
	universalPrimitive := e.class == 0 && !e.constructed
	childDepth := depth
	if (stream && !universalPrimitive) || (!stream && e.constructed && length > 0) {
		var err error
		if childDepth, err = bcDescend(depth); err != nil {
			return err
		}
	}
	if !e.constructed {
		e.content = content
		return nil
	}
	var err error
	e.children, err = parseBCContent(content, childDepth, stream)
	return err
}

// parseBCContent parses the elements inside a constructed element of definite length.
func parseBCContent(content []byte, depth int, stream bool) ([]*bcElement, error) {
	p := bcParser{data: content}
	var elements []*bcElement
	for p.pos < len(p.data) {
		e, err := p.element(depth, stream)
		if err != nil {
			return nil, err
		}
		elements = append(elements, e)
	}
	return elements, nil
}

// indefiniteContent parses the elements inside a constructed element of indefinite length up to the
// end-of-contents octets, which BouncyCastle's IndefiniteLengthInputStream finds only between elements.
func (p *bcParser) indefiniteContent(depth int) ([]*bcElement, error) {
	const eocSize = 2
	var elements []*bcElement
	for {
		if len(p.data)-p.pos < eocSize {
			return nil, errors.New("EOF inside an indefinite-length element")
		}
		if p.data[p.pos] == 0 && p.data[p.pos+1] == 0 {
			p.pos += eocSize
			return elements, nil
		}
		e, err := p.element(depth, true)
		if err != nil {
			return nil, err
		}
		elements = append(elements, e)
	}
}

// tagNumber is ASN1InputStream.readTagNumber.
func (p *bcParser) tagNumber(tag byte) (int, error) {
	const (
		minHighTagNumber = 31
		continuation     = 0x80
		valueBits        = 0x7f
		bitsPerOctet     = 7
		maxShiftable     = 24
	)
	tagNo := int(tag & berHighTagNumber)
	if tagNo != berHighTagNumber {
		return tagNo, nil
	}
	b, ok := p.next()
	if !ok || b < minHighTagNumber {
		return 0, errors.New("corrupted stream - high tag number < 31 found")
	}
	tagNo = int(b & valueBits)
	if tagNo == 0 {
		return 0, errors.New("corrupted stream - invalid high tag number found")
	}
	for b&continuation != 0 {
		if tagNo>>maxShiftable != 0 {
			return 0, errors.New("tag number more than 31 bits")
		}
		tagNo <<= bitsPerOctet
		if b, ok = p.next(); !ok {
			return 0, errors.New("EOF found inside tag value")
		}
		tagNo |= int(b & valueBits)
	}
	return tagNo, nil
}

// length is ASN1InputStream.readLength. It returns true for an indefinite length. Its check against the stream
// limit is left out: a length over the limit is also over the data that is left, which element rejects.
func (p *bcParser) length() (int, bool, error) {
	const (
		invalidLongForm = 0xff
		maxShiftable    = 23
		bitsPerOctet    = 8
	)
	first, ok := p.next()
	switch {
	case !ok:
		return 0, false, errors.New("EOF found when length expected")
	case first < berIndefiniteLength:
		return int(first), false, nil
	case first == berIndefiniteLength:
		return 0, true, nil
	case first == invalidLongForm:
		return 0, false, errors.New("invalid long form definite-length 0xFF")
	}
	length := 0
	for range first &^ berIndefiniteLength {
		octet, more := p.next()
		if !more {
			return 0, false, errors.New("EOF found reading length")
		}
		if length>>maxShiftable != 0 {
			return 0, false, errors.New("long form definite-length more than 31 bits")
		}
		length = length<<bitsPerOctet + int(octet)
	}
	return length, false, nil
}

// checkBC applies the checks that ASN1InputStream makes when it builds an element whose content is parsed.
// Elements of the context, application and private classes are not checked: their content is either raw or
// parsed as elements already.
func (e *bcElement) checkBC() error {
	if e.isTagged() {
		return nil
	}
	if !e.constructed {
		return checkBCPrimitive(e.tagNo, e.content)
	}
	switch e.tagNo {
	case bcTagBitString:
		return checkBCConstructedBitString(e.children)
	case bcTagOctetString:
		return checkBCConstructedOctetString(e.children)
	case bcTagSequence, bcTagSet:
		return nil
	case bcTagExternal:
		return checkBCExternal(e.children)
	default:
		return fmt.Errorf("unknown tag %d encountered", e.tagNo)
	}
}

// checkBCPrimitive applies the checks of the createPrimitive methods that ASN1InputStream.createPrimitiveDERObject
// calls. Strings are not checked.
func checkBCPrimitive(tagNo int, c []byte) error {
	switch tagNo {
	case bcTagBoolean:
		if len(c) != 1 {
			return errors.New("BOOLEAN value should have 1 byte in it")
		}
	case bcTagInteger:
		if isBCMalformedInteger(c) {
			return errors.New("malformed integer")
		}
	case bcTagEnumerated:
		if isBCMalformedInteger(c) {
			return errors.New("malformed enumerated")
		}
	case bcTagBitString:
		return checkBCBitStringContents(c)
	case bcTagNull:
		if len(c) != 0 {
			return errors.New("malformed NULL encoding encountered")
		}
	case bcTagOID, bcTagRelativeOID:
		if len(c) > bcMaxOIDContents || !isBCValidOIDContents(c) {
			return errors.New("invalid OID contents")
		}
	case bcTagUTCTime:
		if !isBCValidUTCTime(c) {
			return errors.New("invalid UTCTime format")
		}
	case bcTagGeneralizedTime:
		if !isBCValidGeneralizedTime(c) {
			return errors.New("invalid GeneralizedTime format")
		}
	case bcTagBMPString:
		if len(c)%2 != 0 {
			return errors.New("malformed BMPString encoding encountered")
		}
	case bcTagOctetString, bcTagObjectDescriptor, bcTagUTF8String, bcTagNumericString, bcTagPrintableString,
		bcTagT61String, bcTagVideotexString, bcTagIA5String, bcTagGraphicString, bcTagVisibleString,
		bcTagGeneralString, bcTagUniversalString:
	default:
		return fmt.Errorf("unknown tag %d encountered", tagNo)
	}
	return nil
}

// isBCMalformedInteger is ASN1Integer.isMalformed: empty, or with a redundant leading sign octet.
func isBCMalformedInteger(c []byte) bool {
	switch len(c) {
	case 0:
		return true
	case 1:
		return false
	default:
		const signBit = 0x80
		return (c[0] == 0 && c[1]&signBit == 0) || (c[0] == 0xff && c[1]&signBit != 0)
	}
}

// isBCValidOIDContents is ASN1RelativeOID.isValidContents: not empty, no subidentifier starts with 0x80 and the
// last one is complete.
func isBCValidOIDContents(c []byte) bool {
	if len(c) == 0 {
		return false
	}
	const continuation = 0x80
	start := true
	for _, b := range c {
		if start && b == continuation {
			return false
		}
		start = b&continuation == 0
	}
	return start
}

// checkBCBitStringContents is ASN1BitString.createPrimitive: one octet of unused bits, at most 7, and some data
// if it is not zero.
func checkBCBitStringContents(c []byte) error {
	const maxPadBits = 7
	if len(c) == 0 {
		return errors.New("truncated BIT STRING detected")
	}
	if c[0] > 0 && (c[0] > maxPadBits || len(c) < 2) {
		return errors.New("invalid pad bits detected")
	}
	return nil
}

// checkBCConstructedBitString checks the nested strings of a constructed BIT STRING as BERBitString does: all of
// them are BIT STRINGs and only the last one has unused bits.
func checkBCConstructedBitString(children []*bcElement) error {
	for i, c := range children {
		if !c.isUniversal(bcTagBitString) {
			return errors.New("unknown object encountered in constructed BIT STRING")
		}
		if i < len(children)-1 && c.bitStringPadBits() != 0 {
			return errors.New("only the last nested bitstring can have padding")
		}
	}
	return nil
}

// checkBCConstructedOctetString checks that the nested strings of a constructed OCTET STRING are OCTET STRINGs.
func checkBCConstructedOctetString(children []*bcElement) error {
	for _, c := range children {
		if !c.isUniversal(bcTagOctetString) {
			return errors.New("unknown object encountered in constructed OCTET STRING")
		}
	}
	return nil
}

// checkBCExternal applies the checks of the ASN1External(ASN1Sequence) constructor: an optional direct reference
// (OID), an optional indirect reference (INTEGER), an optional data value descriptor (anything untagged), then
// the encoding as the last element, which is [0] explicit, [1] an implicit OCTET STRING or [2] an implicit BIT
// STRING.
func checkBCExternal(items []*bcElement) error {
	offset := 0
	item := func() (*bcElement, error) {
		if offset >= len(items) {
			return nil, errors.New("too few objects in input sequence")
		}
		return items[offset], nil
	}
	e, err := item()
	if err != nil {
		return err
	}
	for _, skip := range []func(*bcElement) bool{
		func(e *bcElement) bool { return e.isUniversal(bcTagOID) },
		func(e *bcElement) bool { return e.isUniversal(bcTagInteger) },
		func(e *bcElement) bool { return !e.isTagged() },
	} {
		if !skip(e) {
			continue
		}
		offset++
		if e, err = item(); err != nil {
			return err
		}
	}
	if len(items) != offset+1 {
		return errors.New("input sequence too large")
	}
	if !e.isTagged() {
		return errors.New("no tagged object found in EXTERNAL")
	}
	if e.tagNo > 2 || e.class != berContextSpecific {
		return errors.New("invalid EXTERNAL encoding")
	}
	switch e.tagNo {
	case 0:
		if !e.constructed || len(e.children) != 1 {
			return errors.New("object implicit - explicit expected")
		}
	case 1:
		if e.constructed {
			return checkBCConstructedOctetString(e.children)
		}
	default:
		if e.constructed {
			return checkBCConstructedBitString(e.children)
		}
		return checkBCBitStringContents(e.content)
	}
	return nil
}
